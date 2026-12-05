package compiler

import (
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"sort"
	"strings"
)

// ESPImageOptions configures SPI flash header fields matching `esptool elf2image`.
type ESPImageOptions struct {
	FlashMode string // "qio", "qout", "dio" (default), "dout"
	FlashFreq string // "80m" (default), "40m", "26m", "20m"
	FlashSize string // "1MB", "2MB", "4MB" (default), "8MB", "16MB", "32MB"
}

func encodeESPFlashMode(mode string) (byte, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "dio":
		return 0x02, nil
	case "qio":
		return 0x00, nil
	case "qout":
		return 0x01, nil
	case "dout":
		return 0x03, nil
	default:
		return 0, fmt.Errorf("espimage: unsupported flash_mode %q", mode)
	}
}

func encodeESPFlashFreqForChip(chip, freq string) (byte, error) {
	f := strings.ToLower(strings.TrimSpace(freq))
	if chip == "esp32c6" {
		switch f {
		case "", "80m", "80", "40m", "40":
			return 0x00, nil
		case "20m", "20":
			return 0x02, nil
		default:
			return 0, fmt.Errorf("espimage: unsupported flash_freq %q for esp32c6", freq)
		}
	}
	return encodeESPFlashFreq(freq)
}

func encodeESPFlashFreq(freq string) (byte, error) {
	switch strings.ToLower(strings.TrimSpace(freq)) {
	case "", "80m", "80":
		return 0x0F, nil
	case "40m", "40":
		return 0x00, nil
	case "26m", "26":
		return 0x01, nil
	case "20m", "20":
		return 0x02, nil
	default:
		return 0, fmt.Errorf("espimage: unsupported flash_freq %q", freq)
	}
}

func encodeESPFlashSize(sz string) (byte, error) {
	switch strings.ToUpper(strings.TrimSpace(sz)) {
	case "1MB", "1M":
		return 0x00, nil
	case "2MB", "2M":
		return 0x10, nil
	case "", "4MB", "4M":
		return 0x20, nil
	case "8MB", "8M":
		return 0x30, nil
	case "16MB", "16M":
		return 0x40, nil
	case "32MB", "32M":
		return 0x50, nil
	default:
		return 0, fmt.Errorf("espimage: unsupported flash_size %q", sz)
	}
}

const (
	espImageMagic       = 0xE9
	espChecksumMagic    = 0xEF
	espWPPinDisabled    = 0xEE
	espMMUPageSize      = 0x10000
	espELFSHA256Offset  = 0xB0
	espSPIModeDIO       = 0x02
	espSPIFreq80M       = 0x0F
	espSPISize4MB       = 0x20 // encoded in upper nibble: (2 << 4)
	espHeaderTotalBytes = 24
)

type espChipImageSpec struct {
	chipID    uint16
	iromStart uint32
	iromEnd   uint32
	dromStart uint32
	dromEnd   uint32
}

var espChipImageSpecs = map[string]espChipImageSpec{
	"esp32": {
		chipID:    0,
		iromStart: 0x400D0000,
		iromEnd:   0x40400000,
		dromStart: 0x3F400000,
		dromEnd:   0x3F800000,
	},
	"esp32s2": {
		chipID:    2,
		iromStart: 0x40080000,
		iromEnd:   0x40800000,
		dromStart: 0x3F000000,
		dromEnd:   0x3F3F0000,
	},
	"esp32s3": {
		chipID:    9,
		iromStart: 0x42000000,
		iromEnd:   0x44000000,
		dromStart: 0x3C000000,
		dromEnd:   0x3E000000,
	},
	"esp32c3": {
		chipID:    5,
		iromStart: 0x42000000,
		iromEnd:   0x42800000,
		dromStart: 0x3C000000,
		dromEnd:   0x3C800000,
	},
	"esp32c6": {
		chipID:    13,
		iromStart: 0x42000000,
		iromEnd:   0x43000000,
		dromStart: 0x42000000,
		dromEnd:   0x43000000,
	},
	"esp32c5": {
		chipID:    23,
		iromStart: 0x42000000,
		iromEnd:   0x43000000,
		dromStart: 0x42000000,
		dromEnd:   0x43000000,
	},
}

func (s espChipImageSpec) isFlashMapped(addr uint32) bool {
	return (addr >= s.iromStart && addr < s.iromEnd) || (addr >= s.dromStart && addr < s.dromEnd)
}

type imageSegment struct {
	addr    uint32
	data    []byte
	hasDesc bool // true if segment contains .flash.appdesc or .dram0.bootdesc (must be emitted first)
}

// ConvertESP32ELFToAppBin converts an ESP32/ESP32-S3/ESP32-C3 ELF executable into an
// ESP-IDF application binary (.bin) matching `esptool --chip <chip> elf2image
// --flash-mode dio --flash-freq 80m --flash-size 4MB --elf-sha256-offset 0xb0`
// bit-for-bit in pure Go without launching PyInstaller/Python.
func ConvertESP32ELFToAppBin(chip, elfPath string) ([]byte, error) {
	return ConvertESP32ELFToAppBinWithOptions(chip, elfPath, ESPImageOptions{})
}

// ConvertESP32ELFToAppBinWithOptions converts an ESP32/S2/S3/C3/C5/C6 application ELF
// into an ESP-IDF application binary with explicit SPI flash mode/frequency/size encoding
// and --elf-sha256-offset 0xb0 patching.
func ConvertESP32ELFToAppBinWithOptions(chip, elfPath string, opts ESPImageOptions) ([]byte, error) {
	return convertESP32ELF(chip, elfPath, opts, true)
}

// ConvertESP32BootloaderELFToBin converts an ESP-IDF bootloader_*.elf into a bootloader.bin
// with the requested SPI flash mode/frequency/size header bytes (without app 0xb0 SHA patching),
// matching `esptool --chip <chip> elf2image` bit-for-bit in ~2ms.
func ConvertESP32BootloaderELFToBin(chip, elfPath string, opts ESPImageOptions) ([]byte, error) {
	return convertESP32ELF(chip, elfPath, opts, false)
}

func convertESP32ELF(chip, elfPath string, opts ESPImageOptions, patchAppELFSHA bool) ([]byte, error) {
	if _, ok := espChipImageSpecs[chip]; !ok {
		return nil, fmt.Errorf("espimage: unsupported chip %q", chip)
	}
	rawELF, err := os.ReadFile(elfPath)
	if err != nil {
		return nil, fmt.Errorf("espimage: read elf %s: %w", elfPath, err)
	}
	ef, err := elf.Open(elfPath)
	if err != nil {
		return nil, fmt.Errorf("espimage: parse elf %s: %w", elfPath, err)
	}
	defer ef.Close()

	// 1. Collect all loadable (SHF_ALLOC, non-SHT_NOBITS, non-empty) sections.
	var rawSegs []imageSegment
	for _, sec := range ef.Sections {
		if (sec.Flags&elf.SHF_ALLOC) == 0 || sec.Type == elf.SHT_NOBITS || sec.Size == 0 {
			continue
		}
		data, err := sec.Data()
		if err != nil {
			return nil, fmt.Errorf("espimage: read section %s: %w", sec.Name, err)
		}
		// Pad each section to 4-byte alignment matching esptool ELFFile.load_sections.
		if rem := len(data) % 4; rem != 0 {
			padded := make([]byte, len(data)+(4-rem))
			copy(padded, data)
			data = padded
		} else {
			cp := make([]byte, len(data))
			copy(cp, data)
			data = cp
		}
		rawSegs = append(rawSegs, imageSegment{
			addr:    uint32(sec.Addr),
			data:    data,
			hasDesc: sec.Name == ".flash.appdesc" || sec.Name == ".dram0.bootdesc",
		})
	}
	if len(rawSegs) == 0 {
		return nil, fmt.Errorf("espimage: no loadable ELF sections in %s", elfPath)
	}

	var elfSumPtr *[32]byte
	if patchAppELFSHA {
		sum := sha256.Sum256(rawELF)
		elfSumPtr = &sum
	}
	return packESPSegmentsToAppBin(chip, uint32(ef.Entry), rawSegs, opts, elfSumPtr)
}

func packESPSegmentsToAppBin(chip string, entry uint32, rawSegs []imageSegment, opts ESPImageOptions, appELFSHA *[32]byte) ([]byte, error) {
	spec, ok := espChipImageSpecs[chip]
	if !ok {
		return nil, fmt.Errorf("espimage: unsupported chip %q", chip)
	}
	spiModeByte, err := encodeESPFlashMode(opts.FlashMode)
	if err != nil {
		return nil, err
	}
	spiFreqByte, err := encodeESPFlashFreqForChip(chip, opts.FlashFreq)
	if err != nil {
		return nil, err
	}
	spiSizeByte, err := encodeESPFlashSize(opts.FlashSize)
	if err != nil {
		return nil, err
	}
	if len(rawSegs) == 0 {
		return nil, fmt.Errorf("espimage: no loadable segments")
	}

	sortedSegs := append([]imageSegment(nil), rawSegs...)
	sort.Slice(sortedSegs, func(i, j int) bool { return sortedSegs[i].addr < sortedSegs[j].addr })

	// 2. Merge contiguous sections (matching esptool merge_adjacent_segments).
	merged := make([]imageSegment, 0, len(sortedSegs))
	for _, seg := range sortedSegs {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if last.addr+uint32(len(last.data)) == seg.addr &&
				spec.isFlashMapped(last.addr) == spec.isFlashMapped(seg.addr) {
				last.data = append(last.data, seg.data...)
				if seg.hasDesc {
					last.hasDesc = true
				}
				continue
			}
		}
		cp := make([]byte, len(seg.data))
		copy(cp, seg.data)
		merged = append(merged, imageSegment{
			addr:    seg.addr,
			data:    cp,
			hasDesc: seg.hasDesc,
		})
	}

	var flashSegs []imageSegment
	var ramSegs []imageSegment
	for _, seg := range merged {
		if spec.isFlashMapped(seg.addr) {
			flashSegs = append(flashSegs, seg)
		} else {
			ramSegs = append(ramSegs, seg)
		}
	}
	// Match esptool segment ordering on unified-address-space RISC-V chips (ESP32-C5/C6):
	// the segment containing .flash.appdesc (for apps) or .dram0.bootdesc (for bootloaders)
	// MUST be placed at index 0 so esp_app_desc / esp_bootloader_desc resides at fixed offset 0x20.
	prioritizeDescSegment := func(segs []imageSegment) {
		sort.SliceStable(segs, func(i, j int) bool {
			return segs[i].hasDesc && !segs[j].hasDesc
		})
	}
	prioritizeDescSegment(flashSegs)
	prioritizeDescSegment(ramSegs)

	// 3. Lay out segments with 64 KiB MMU flash page alignment, splitting RAM segments as filler
	// exactly as esptool ESP32FirmwareImage.save() does.
	var emitted []imageSegment
	pos := uint32(espHeaderTotalBytes)

	emit := func(seg imageSegment) {
		emitted = append(emitted, seg)
		pos += 8 + uint32(len(seg.data))
	}

	for _, fseg := range flashSegs {
		// Data for fseg begins at pos + 8; we need (pos + 8) % 64KB == fseg.addr % 64KB.
		padLen := (fseg.addr - (pos + 8)) & (espMMUPageSize - 1)
		for padLen > 0 {
			if padLen < 8 {
				padLen += espMMUPageSize
			}
			if len(ramSegs) == 0 {
				// No RAM segments left: emit zero-filled dummy segment at addr 0.
				emit(imageSegment{addr: 0, data: make([]byte, padLen-8)})
				padLen = 0
				break
			}
			rseg := ramSegs[0]
			need := uint32(len(rseg.data)) + 8
			if need <= padLen {
				emit(rseg)
				ramSegs = ramSegs[1:]
				padLen -= need
			} else {
				splitLen := padLen - 8
				if splitLen == 0 {
					// Cannot emit 0-byte split; advance to next 64KB page.
					padLen += espMMUPageSize
					continue
				}
				emit(imageSegment{addr: rseg.addr, data: rseg.data[:splitLen]})
				ramSegs[0] = imageSegment{
					addr: rseg.addr + splitLen,
					data: rseg.data[splitLen:],
				}
				padLen = 0
			}
		}
		emit(fseg)
	}
	for _, rseg := range ramSegs {
		emit(rseg)
	}

	if len(emitted) > 16 {
		return nil, fmt.Errorf("espimage: too many output segments (%d > ESP_IMAGE_MAX_SEGMENTS=16)", len(emitted))
	}

	// 4. Serialize header + segments into final image buffer.
	totalEst := int(pos) + 64
	out := make([]byte, espHeaderTotalBytes, totalEst)
	out[0] = espImageMagic
	out[1] = byte(len(emitted))
	out[2] = spiModeByte
	out[3] = spiSizeByte | spiFreqByte
	binary.LittleEndian.PutUint32(out[4:8], entry)

	// Extended 16-byte ESP32 header (bytes 8..23)
	out[8] = espWPPinDisabled
	out[9], out[10], out[11] = 0, 0, 0
	binary.LittleEndian.PutUint16(out[12:14], spec.chipID)
	out[14] = 0                                       // min_chip_rev (legacy)
	binary.LittleEndian.PutUint16(out[15:17], 0)      // min_chip_rev_full
	binary.LittleEndian.PutUint16(out[17:19], 0xFFFF) // max_chip_rev_full
	out[19], out[20], out[21], out[22] = 0, 0, 0, 0
	out[23] = 1 // hash_appended = true

	// Record segment data slices so we compute checksum AFTER patching 0xb0 ELF SHA-256.
	type dataSpan struct{ start, end int }
	spans := make([]dataSpan, 0, len(emitted))
	var segHdr [8]byte
	for _, seg := range emitted {
		binary.LittleEndian.PutUint32(segHdr[0:4], seg.addr)
		binary.LittleEndian.PutUint32(segHdr[4:8], uint32(len(seg.data)))
		out = append(out, segHdr[:]...)
		start := len(out)
		out = append(out, seg.data...)
		spans = append(spans, dataSpan{start: start, end: len(out)})
	}

	// 5. Patch --elf-sha256-offset 0xb0 with SHA-256 of the raw ELF file (application images only).
	if appELFSHA != nil {
		if len(out) < espELFSHA256Offset+32 {
			return nil, fmt.Errorf("espimage: image too short (%dB) for elf sha256 at 0x%x", len(out), espELFSHA256Offset)
		}
		copy(out[espELFSHA256Offset:espELFSHA256Offset+32], appELFSHA[:])
	}

	// 6. Compute XOR checksum over all segment payload bytes (seeded with 0xEF).
	checksum := byte(espChecksumMagic)
	for _, sp := range spans {
		for _, b := range out[sp.start:sp.end] {
			checksum ^= b
		}
	}

	// Pad with 0x00 so (len(out) + 1) is a multiple of 16, then append checksum.
	padTo16 := (16 - ((len(out) + 1) % 16)) % 16
	for i := 0; i < padTo16; i++ {
		out = append(out, 0x00)
	}
	out = append(out, checksum)

	// 7. Append 32-byte SHA-256 digest over entire image up to and including checksum.
	imgSum := sha256.Sum256(out)
	out = append(out, imgSum[:]...)
	return out, nil
}

// FlashSegment represents one binary blob placed at a fixed SPI flash offset during merge-bin.
type FlashSegment struct {
	Offset int
	Data   []byte
}

// MergeESP32Bin produces an unpadded merged SPI flash image identical to
// `esptool merge-bin --flash-mode keep --flash-freq keep --flash-size keep`.
// Gaps between segments are filled with 0xFF (erased NOR flash state).
func MergeESP32Bin(segments []FlashSegment) ([]byte, error) {
	if len(segments) == 0 {
		return nil, fmt.Errorf("espimage: no flash segments to merge")
	}
	ordered := append([]FlashSegment(nil), segments...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Offset < ordered[j].Offset })

	maxEnd := 0
	for i, seg := range ordered {
		if seg.Offset < 0 {
			return nil, fmt.Errorf("espimage: negative flash offset %d", seg.Offset)
		}
		if i > 0 {
			prev := ordered[i-1]
			if prev.Offset+len(prev.Data) > seg.Offset {
				return nil, fmt.Errorf("espimage: overlapping flash segments at 0x%x and 0x%x", prev.Offset, seg.Offset)
			}
		}
		if end := seg.Offset + len(seg.Data); end > maxEnd {
			maxEnd = end
		}
	}

	buf := make([]byte, maxEnd)
	for i := range buf {
		buf[i] = 0xFF
	}
	for _, seg := range ordered {
		copy(buf[seg.Offset:seg.Offset+len(seg.Data)], seg.Data)
	}
	return buf, nil
}
