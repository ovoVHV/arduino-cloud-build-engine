package compiler

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

const (
	espPartitionTableSize  = 0xC00 // 3072 bytes
	espPartitionEntrySize  = 32
	espPartitionMagic0     = 0xAA
	espPartitionMagic1     = 0x50
	espPartitionMD5Magic0  = 0xEB
	espPartitionMD5Magic1  = 0xEB
	espDefaultTableEndAddr = 0x9000
)

// PartitionTableResult holds the compiled binary partition table plus discovered app offsets/limits.
type PartitionTableResult struct {
	Data          []byte
	AppOffset     int
	AppMaxBytes   int64
	OTADataOffset int
	HasOTAData    bool
}

var partitionTypeMap = map[string]byte{
	"app":             0x00,
	"data":            0x01,
	"bootloader":      0x02,
	"partition_table": 0x03,
}

var appSubTypeMap = map[string]byte{
	"factory": 0x00,
	"ota_0":   0x10, "ota_1": 0x11, "ota_2": 0x12, "ota_3": 0x13,
	"ota_4": 0x14, "ota_5": 0x15, "ota_6": 0x16, "ota_7": 0x17,
	"ota_8": 0x18, "ota_9": 0x19, "ota_10": 0x1A, "ota_11": 0x1B,
	"ota_12": 0x1C, "ota_13": 0x1D, "ota_14": 0x1E, "ota_15": 0x1F,
	"test": 0x20,
}

var dataSubTypeMap = map[string]byte{
	"ota":       0x00,
	"phy":       0x01,
	"nvs":       0x02,
	"coredump":  0x03,
	"nvs_keys":  0x04,
	"efuse":     0x05,
	"undefined": 0x06,
	"esphttpd":  0x80,
	"fat":       0x81,
	"spiffs":    0x82,
	"littlefs":  0x83,
}

// partitionSchemeCSVOverrides maps boards.txt PartitionScheme menu keys whose CSV filename
// differs from the menu key name (from ESP32 Core 4.0.0 boards.txt).
var partitionSchemeCSVOverrides = map[string]string{
	"defaultffat":          "default_ffat",
	"fatflash":             "ffat",
	"rainmaker_4MB":        "rainmaker_4MB_no_ota",
	"storage_4MB":          "storage_4MB_noota",
	"app5M_fat24M_32MB":    "large_fat_32MB",
	"app5M_little24M_32MB": "large_littlefs_32MB",
	"app13M_data7M_32MB":   "default_32MB",
}

func partitionName(scheme string) string {
	scheme = strings.TrimSpace(scheme)
	if scheme == "" {
		scheme = "default"
	}
	if mapped, ok := partitionSchemeCSVOverrides[scheme]; ok {
		scheme = mapped
	}
	return scheme
}

func withoutPartition(args []string) []string {
	var out []string
	for _, arg := range args {
		if !strings.HasPrefix(strings.TrimPrefix(arg, "-D"), "ARDUINO_PARTITION_") {
			out = append(out, arg)
		}
	}
	return out
}

func partitionProfileMatches(prof *FastPathProfile, scheme string) bool {
	want := "-DARDUINO_PARTITION_" + partitionName(scheme)
	for _, args := range [][]string{prof.CompileArgs, prof.CCompileArgs} {
		seen := false
		for _, arg := range args {
			if strings.HasPrefix(arg, "-DARDUINO_PARTITION_") {
				if seen || (arg != want && arg != want+"=1") {
					return false
				}
				seen = true
			}
		}
		if !seen {
			return false
		}
	}
	return true
}

// Resolve the board menu in the selected SDK, independently of the fast
// profile, packaging aliases and the bytes supplied by the compiler.
func (r *Runner) expectedPartitions(input *boards.NormalizedInput, core string) ([]byte, error) {
	root := filepath.Join(r.cfg.BaseDir, input.Spec.PlatSubdir)
	if core == "" {
		dirs, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		for _, d := range dirs {
			if boards.IsValidCoreVersion(d.Name()) {
				if core != "" {
					return nil, fmt.Errorf("ambiguous ESP32 SDK version")
				}
				core = d.Name()
			}
		}
	}
	if !boards.IsValidCoreVersion(core) {
		return nil, fmt.Errorf("invalid ESP32 core version")
	}
	platform := filepath.Join(root, core)
	key := input.Spec.ProfileKey()
	if scheme := input.BoardOptions["PartitionScheme"]; scheme != "" {
		key += ".menu.PartitionScheme." + scheme
	}
	key += ".build.partitions"
	var name string
	if cached, ok := r.partitionTables.Load(platform + ":" + key); ok {
		return cached.([]byte), nil
	}
	raw, err := os.ReadFile(filepath.Join(platform, "boards.txt"))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, found := strings.CutPrefix(line, key+"="); found {
			name = strings.TrimSpace(value)
		}
	}
	if name == "" || strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return nil, fmt.Errorf("missing or invalid ESP32 %s on %s", key, core)
	}
	table, err := CompilePartitionCSVFile(filepath.Join(platform, "tools", "partitions", name+".csv"))
	if err != nil {
		return nil, err
	}
	r.partitionTables.Store(platform+":"+key, table.Data)
	return table.Data, nil
}

func (r *Runner) ValidateFirmware(input *boards.NormalizedInput, core string, data []byte) (string, error) {
	return r.validateFirmware(input, core, data, nil)
}

func (r *Runner) validateFirmware(input *boards.NormalizedInput, core string, data []byte, usage *MemoryUsage) (string, error) {
	if !input.Spec.ArchPool.IsESP32() {
		return "", nil
	}
	want, err := r.expectedPartitions(input, core)
	if err != nil {
		return "", err
	}
	if err := checkMergedLayout(input, data, want, usage); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data[0x8000:0x8c00])), nil
}

func checkMergedLayout(input *boards.NormalizedInput, data, expected []byte, usage *MemoryUsage) error {
	mb := boards.FlashMB(input.Spec.Chip, input.BoardOptions)
	if input.Spec.BaseFQBN == "esp32:esp32:XIAO_ESP32S3" {
		mb = 8
	}
	limit := uint64(mb) << 20
	const appStart = 0x10000
	if len(data) < appStart+espHeaderTotalBytes || uint64(len(data)) > limit {
		return fmt.Errorf("invalid ESP32 merged image length for %dMB flash", mb)
	}
	boot := 0
	switch input.Spec.Chip {
	case "esp32", "esp32s2":
		boot = 0x1000
	case "esp32c5":
		boot = 0x2000
	}
	chip, ok := espChipImageSpecs[input.Spec.Chip]
	if !ok || 1<<(data[boot+3]>>4) != mb {
		return fmt.Errorf("unexpected ESP32 bootloader flash size or chip")
	}
	if _, err := checkESPImage(data[boot:0x8000], 0x8000-boot, chip.chipID); err != nil {
		return fmt.Errorf("bootloader: %w", err)
	}
	type span struct{ start, end uint64 }
	var used []span
	var appSize int
	for pos := 0x8000; pos < 0x8000+espPartitionTableSize; pos += espPartitionEntrySize {
		rec := data[pos : pos+espPartitionEntrySize]
		magic := binary.LittleEndian.Uint16(rec)
		if magic == 0xebeb {
			sum := md5.Sum(data[0x8000:pos])
			if !erased(rec[2:16]) || !bytes.Equal(rec[16:], sum[:]) || !erased(data[pos+espPartitionEntrySize:0x8000+espPartitionTableSize]) {
				return fmt.Errorf("invalid ESP32 partition checksum or trailer")
			}
			if appSize == 0 {
				return fmt.Errorf("missing factory or ota_0 app at %#x", appStart)
			}
			if !bytes.Equal(data[0x8000:0x8c00], expected) {
				return fmt.Errorf("ESP32 partition table does not match requested board and scheme")
			}
			n, err := checkESPImage(data[appStart:], appSize, chip.chipID)
			if err != nil {
				return fmt.Errorf("application: %w", err)
			}
			// CLI and fast paths must report the same validated APP extent,
			// not the ELF section sum, merged file size or erased trailer.
			if usage != nil {
				usage.FlashBytes = int64(n)
				usage.FlashMaxBytes = int64(appSize)
			}
			return nil
		}
		start := uint64(binary.LittleEndian.Uint32(rec[4:]))
		size := uint64(binary.LittleEndian.Uint32(rec[8:]))
		if magic != 0x50aa || size == 0 || start < espDefaultTableEndAddr || start+size > limit {
			return fmt.Errorf("invalid or out-of-range ESP32 partition at %#x for %dMB flash", pos, mb)
		}
		if size%0x1000 != 0 || start%0x1000 != 0 || (rec[2] == 0 && start%0x10000 != 0) {
			return fmt.Errorf("misaligned ESP32 partition at %#x", start)
		}
		for _, other := range used {
			if start < other.end && other.start < start+size {
				return fmt.Errorf("overlapping ESP32 partitions at %#x and %#x", start, other.start)
			}
		}
		used = append(used, span{start, start + size})
		if rec[2] == 1 && rec[3] == 0 {
			// Only otadata authorizes this write. Both audited SDKs ship the
			// same boot_app0.bin; keep the pin in sync with esp-layouts.mjs.
			const otaSHA = "f94c5d786a7a8fab06ac5d10e33bf37711a6697636dc037559ea19cc410a17f0"
			if start != 0xe000 || size != 0x2000 || fmt.Sprintf("%x", sha256.Sum256(data[0xe000:appStart])) != otaSHA {
				return fmt.Errorf("invalid ESP32 OTA initialization data or layout")
			}
		}
		if rec[2] == 0 && start == appStart && (rec[3] == 0 || rec[3] == 0x10) {
			appSize = int(size)
		}
	}
	return fmt.Errorf("missing ESP32 partition checksum")
}

func erased(b []byte) bool {
	for _, v := range b {
		if v != 0xff {
			return false
		}
	}
	return true
}

// Both executable images end at the aligned checksum and optional digest.
func checkESPImage(app []byte, capacity int, chipID uint16) (int, error) {
	limit := min(len(app), capacity)
	if limit < espHeaderTotalBytes || app[0] != espImageMagic || app[1] == 0 || app[1] > 16 || app[23] > 1 || binary.LittleEndian.Uint16(app[12:]) != chipID {
		return 0, fmt.Errorf("invalid ESP32 image header")
	}
	pos, checksum := espHeaderTotalBytes, byte(espChecksumMagic)
	for i := 0; i < int(app[1]); i++ {
		if pos+8 > limit {
			return 0, fmt.Errorf("truncated ESP32 segment header")
		}
		n := binary.LittleEndian.Uint32(app[pos+4:])
		pos += 8
		if n%4 != 0 || n > uint32(limit-pos) {
			return 0, fmt.Errorf("invalid ESP32 image segment length")
		}
		for _, v := range app[pos : pos+int(n)] {
			checksum ^= v
		}
		pos += int(n)
	}
	end := (pos + 16) &^ 15
	if end > limit || app[end-1] != checksum {
		return 0, fmt.Errorf("invalid ESP32 image checksum or length")
	}
	if app[23] == 1 {
		sum := sha256.Sum256(app[:end])
		if end+len(sum) > limit || !bytes.Equal(app[end:end+len(sum)], sum[:]) {
			return 0, fmt.Errorf("invalid ESP32 image digest or length")
		}
		end += len(sum)
	}
	if !erased(app[end:]) {
		return 0, fmt.Errorf("unexpected data after ESP32 image")
	}
	return end, nil
}

// ResolvePartitionCSVPath resolves the same build.partitions value as the macro.
func ResolvePartitionCSVPath(partitionsDir, scheme string) (string, error) {
	scheme = partitionName(scheme)
	if strings.Contains(scheme, "..") || strings.ContainsAny(scheme, `/\`) {
		return "", fmt.Errorf("partitions: unsafe partition scheme %q", scheme)
	}
	p := filepath.Join(partitionsDir, scheme+".csv")
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return "", fmt.Errorf("partitions: csv not found for scheme %q (%s)", scheme, p)
	}
	return p, nil
}

// CompilePartitionCSVFile compiles an ESP-IDF partition CSV file into a 3072-byte binary
// partition table bit-for-bit identical to `gen_esp32part.py`.
func CompilePartitionCSVFile(csvPath string) (*PartitionTableResult, error) {
	raw, err := os.ReadFile(csvPath)
	if err != nil {
		return nil, fmt.Errorf("partitions: read %s: %w", csvPath, err)
	}
	return CompilePartitionCSV(string(raw))
}

// CompilePartitionCSV compiles raw ESP-IDF partition CSV content into a 3072-byte binary
// partition table with MD5 checksum trailer matching `gen_esp32part.py`.
func CompilePartitionCSV(csvContent string) (*PartitionTableResult, error) {
	var entryBytes []byte
	var curEnd uint32 = espDefaultTableEndAddr
	res := &PartitionTableResult{
		AppOffset:     0x10000,
		OTADataOffset: 0xE000,
	}
	foundApp := false

	for lineNo, rawLine := range strings.Split(csvContent, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if hashIdx := strings.IndexByte(line, '#'); hashIdx >= 0 {
			line = strings.TrimSpace(line[:hashIdx])
		}
		if line == "" {
			continue
		}
		cols := strings.Split(line, ",")
		if len(cols) < 5 {
			return nil, fmt.Errorf("partitions: line %d has %d columns, need >= 5", lineNo+1, len(cols))
		}
		name := strings.TrimSpace(cols[0])
		typeStr := strings.ToLower(strings.TrimSpace(cols[1]))
		subStr := strings.ToLower(strings.TrimSpace(cols[2]))
		offStr := strings.TrimSpace(cols[3])
		sizeStr := strings.TrimSpace(cols[4])
		flagsStr := ""
		if len(cols) >= 6 {
			flagsStr = strings.TrimSpace(cols[5])
		}

		pType, err := parsePartitionType(typeStr)
		if err != nil {
			return nil, fmt.Errorf("partitions: line %d (%s): %w", lineNo+1, name, err)
		}
		pSub, err := parsePartitionSubType(pType, subStr)
		if err != nil {
			return nil, fmt.Errorf("partitions: line %d (%s): %w", lineNo+1, name, err)
		}
		pSize, err := parseESPSize(sizeStr)
		if err != nil || pSize == 0 {
			return nil, fmt.Errorf("partitions: line %d (%s): invalid size %q", lineNo+1, name, sizeStr)
		}

		var pOff uint32
		if offStr == "" {
			align := uint32(0x1000)
			if pType == 0x00 {
				align = 0x10000 // app partitions align to 64 KiB
			}
			pOff = (curEnd + align - 1) &^ (align - 1)
		} else {
			pOff, err = parseESPSize(offStr)
			if err != nil {
				return nil, fmt.Errorf("partitions: line %d (%s): invalid offset %q", lineNo+1, name, offStr)
			}
		}
		if pOff+pSize > curEnd {
			curEnd = pOff + pSize
		}

		var flags uint32
		if flagsStr != "" {
			for _, f := range strings.Split(flagsStr, ":") {
				switch strings.ToLower(strings.TrimSpace(f)) {
				case "":
				case "encrypted":
					flags |= 1 << 0
				case "readonly":
					flags |= 1 << 1
				default:
					return nil, fmt.Errorf("partitions: line %d (%s): unknown flag %q", lineNo+1, name, f)
				}
			}
		}

		if pType == 0x00 && !foundApp {
			foundApp = true
			res.AppOffset = int(pOff)
			res.AppMaxBytes = int64(pSize)
		}
		if pType == 0x01 && pSub == 0x00 {
			res.HasOTAData = true
			res.OTADataOffset = int(pOff)
		}

		var rec [espPartitionEntrySize]byte
		rec[0] = espPartitionMagic0
		rec[1] = espPartitionMagic1
		rec[2] = pType
		rec[3] = pSub
		binary.LittleEndian.PutUint32(rec[4:8], pOff)
		binary.LittleEndian.PutUint32(rec[8:12], pSize)
		lbl := []byte(name)
		if len(lbl) > 16 {
			lbl = lbl[:16]
		}
		copy(rec[12:28], lbl)
		binary.LittleEndian.PutUint32(rec[28:32], flags)
		entryBytes = append(entryBytes, rec[:]...)
	}

	if len(entryBytes) == 0 {
		return nil, fmt.Errorf("partitions: empty partition table")
	}
	if len(entryBytes)+espPartitionEntrySize > espPartitionTableSize {
		return nil, fmt.Errorf("partitions: table exceeds %d bytes", espPartitionTableSize)
	}

	out := make([]byte, espPartitionTableSize)
	for i := range out {
		out[i] = 0xFF
	}
	copy(out, entryBytes)

	// Append 32-byte MD5 checksum entry matching gen_esp32part.py
	md5Off := len(entryBytes)
	out[md5Off] = espPartitionMD5Magic0
	out[md5Off+1] = espPartitionMD5Magic1
	sum := md5.Sum(entryBytes)
	copy(out[md5Off+16:md5Off+32], sum[:])

	res.Data = out
	return res, nil
}

func parsePartitionType(s string) (byte, error) {
	if v, ok := partitionTypeMap[s]; ok {
		return v, nil
	}
	n, err := strconv.ParseUint(s, 0, 8)
	if err != nil {
		return 0, fmt.Errorf("unknown partition type %q", s)
	}
	return byte(n), nil
}

func parsePartitionSubType(pType byte, s string) (byte, error) {
	if pType == 0x00 {
		if v, ok := appSubTypeMap[s]; ok {
			return v, nil
		}
	} else if pType == 0x01 {
		if v, ok := dataSubTypeMap[s]; ok {
			return v, nil
		}
	}
	n, err := strconv.ParseUint(s, 0, 8)
	if err != nil {
		return 0, fmt.Errorf("unknown partition subtype %q for type 0x%02x", s, pType)
	}
	return byte(n), nil
}

func parseESPSize(s string) (uint32, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty size")
	}
	mult := uint64(1)
	last := s[len(s)-1]
	if last == 'K' || last == 'k' {
		mult = 1024
		s = s[:len(s)-1]
	} else if last == 'M' || last == 'm' {
		mult = 1024 * 1024
		s = s[:len(s)-1]
	}
	val, err := strconv.ParseUint(s, 0, 64)
	if err != nil {
		return 0, err
	}
	return uint32(val * mult), nil
}
