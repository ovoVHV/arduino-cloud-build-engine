package compiler

import (
	"crypto/md5"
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

// Check the actual merged image on both CLI and fast paths. A short app
// does not imply that OTA, data or coredump partitions fit the flash.
func checkMergedLayout(input *boards.NormalizedInput, data []byte) error {
	if !input.Spec.ArchPool.IsESP32() {
		return nil
	}
	mb := boards.FlashMB(input.Spec.Chip, input.BoardOptions)
	if input.Spec.BaseFQBN == "esp32:esp32:XIAO_ESP32S3" {
		mb = 8
	}
	limit := uint64(mb) << 20
	if len(data) < 0x8000+espPartitionTableSize || uint64(len(data)) > limit {
		return fmt.Errorf("invalid ESP32 merged image length for %dMB flash", mb)
	}
	hasApp := false
	for pos := 0x8000; pos < 0x8000+espPartitionTableSize; pos += espPartitionEntrySize {
		rec := data[pos : pos+espPartitionEntrySize]
		magic := binary.LittleEndian.Uint16(rec)
		if hasApp && (magic == 0xebeb || magic == 0xffff) {
			return nil
		}
		start := uint64(binary.LittleEndian.Uint32(rec[4:]))
		size := uint64(binary.LittleEndian.Uint32(rec[8:]))
		if magic != 0x50aa || size == 0 || start < espDefaultTableEndAddr || start+size > limit {
			return fmt.Errorf("invalid or out-of-range ESP32 partition at %#x for %dMB flash", pos, mb)
		}
		if rec[2] == 0 && start == 0x10000 {
			hasApp = true
		}
	}
	return fmt.Errorf("unterminated ESP32 partition table")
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
