package compiler

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestWholeMergedTableLimit(t *testing.T) {
	input, err := boards.ValidateAndNormalize("esp32:esp32:esp32s3", nil, "void setup(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Deliberately unsorted adjacent entries. The app image (including
	// the digest) fits the 4 KiB factory slot exactly, followed by erased bytes.
	table, err := CompilePartitionCSV("data,data,nvs,0x11000,4K\napp,app,factory,0x10000,4K\n")
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 0x12000)
	copy(data[0x8000:], table.Data)
	app := data[0x10000:]
	app[0], app[1], app[12], app[23] = 0xe9, 1, 9, 1
	binary.LittleEndian.PutUint32(app[28:], 4096-80)
	app[4096-33] = 0xef
	digest := sha256.Sum256(app[:4096-32])
	copy(app[4096-32:], digest[:])
	for i := 4096; i < len(app); i++ {
		app[i] = 0xff
	}
	copy(data[:0x8000], app)
	data[3] = 0x20
	digest = sha256.Sum256(data[:4096-32])
	copy(data[4096-32:], digest[:])
	for i := 4096; i < 0x8000; i++ {
		data[i] = 0xff
	}
	usage := MemoryUsage{FlashBytes: 123, FlashMaxBytes: 456, RAMBytes: 99}
	if err := checkMergedLayout(input, data, table.Data, &usage); err != nil {
		t.Fatal(err)
	}
	if usage.FlashBytes != 4096 || usage.FlashMaxBytes != 4096 || usage.RAMBytes != 99 {
		t.Fatalf("must include digest, exclude bootloader and erased padding: %+v", usage)
	}
	for _, tc := range []struct {
		name   string
		offset int
		value  uint32
	}{
		{"missing boot", 0, 0}, {"boot checksum", 32, 1}, {"boot digest", 4090, 0},
		{"boot chip", 12, 2}, {"boot beyond table", 28, 0x8000},
		{"past flash", 0x8004, 0x400000},
		{"overflow", 0x8004, 0xfffff000},
		{"overlap", 0x8028, 0x2000},
		{"unaligned data", 0x8004, 0x12001},
		{"unaligned second app", 0x8002, 0x10000000},
		{"data instead of app", 0x8022, 1},
		{"ota_1 instead of factory or ota_0", 0x8022, 0x1100},
		{"digest outside app", 0x8028, 4095},
		{"segment outside app", 0x1001c, 8192},
		{"segment length overflow", 0x1001c, 0xfffffffc},
		{"missing app", 0x10000, 0},
		{"no segments", 0x10000, 0xe9},
		{"app checksum", 0x10020, 1},
		{"app digest", 0x10ff0, 1},
		{"unexpected trailing bytes", 0x11000, 0},
		{"missing table digest", 0x8040, 0xffffffff},
		{"table digest", 0x8050, 0},
		{"garbage after digest", 0x8060, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := append([]byte(nil), data...)
			binary.LittleEndian.PutUint32(b[tc.offset:], tc.value)
			if tc.offset < 0x8040 {
				sum := md5.Sum(b[0x8000:0x8040])
				copy(b[0x8050:], sum[:])
			}
			if checkMergedLayout(input, b, b[0x8000:0x8c00], nil) == nil {
				t.Fatal("accepted invalid image")
			}
		})
	}
	for _, end := range []int{0x8c00, 0x10018, 0x1001f, 0x10fff} {
		if checkMergedLayout(input, data[:end], table.Data, nil) == nil {
			t.Fatalf("accepted truncation at %#x", end)
		}
	}
	ota, err := CompilePartitionCSV("otadata,data,ota,0xe000,8K\napp,app,factory,0x10000,4K\n")
	if err != nil {
		t.Fatal(err)
	}
	copy(data[0x8000:], ota.Data)
	for i := 0xe000; i < 0x10000; i++ {
		data[i] = 0xff
	}
	binary.LittleEndian.PutUint32(data[0xe000:], 1)
	binary.LittleEndian.PutUint32(data[0xe01c:], 0x4743989a)
	binary.LittleEndian.PutUint32(data[0xf000:], 0)
	if err := checkMergedLayout(input, data, ota.Data, nil); err != nil {
		t.Fatal(err)
	}
	for _, pos := range []int{0xe000, 0xe01c, 0xf000, 0xffff} {
		data[pos] ^= 1
		if checkMergedLayout(input, data, ota.Data, nil) == nil {
			t.Fatalf("accepted corrupted otadata at %#x", pos)
		}
		data[pos] ^= 1
	}
}

func TestCompilePartitionCSVAndBoardOptionSplit(t *testing.T) {
	const hugeAppCSV = `# Name,   Type, SubType, Offset,  Size, Flags
nvs,      data, nvs,     0x9000,  0x5000,
otadata,  data, ota,     0xe000,  0x2000,
app0,     app,  ota_0,   0x10000, 0x300000,
spiffs,   data, spiffs,  0x310000,0xE0000,
coredump, data, coredump,0x3F0000,0x10000,
`
	res, err := CompilePartitionCSV(hugeAppCSV)
	if err != nil {
		t.Fatalf("CompilePartitionCSV: %v", err)
	}
	if len(res.Data) != 3072 {
		t.Fatalf("partition bin len=%d want 3072", len(res.Data))
	}
	if res.AppOffset != 0x10000 || res.AppMaxBytes != 0x300000 {
		t.Fatalf("appOffset=0x%x appMax=0x%x want 0x10000 / 0x300000", res.AppOffset, res.AppMaxBytes)
	}
	// Verify 5 entries (160 bytes) + MD5 trailer at byte 160
	if res.Data[0] != 0xAA || res.Data[1] != 0x50 {
		t.Fatalf("bad entry magic: %x %x", res.Data[0], res.Data[1])
	}
	if res.Data[160] != 0xEB || res.Data[161] != 0xEB {
		t.Fatalf("bad MD5 magic at 160: %x %x", res.Data[160], res.Data[161])
	}
	wantMD5 := md5.Sum(res.Data[:160])
	for i := 0; i < 16; i++ {
		if res.Data[176+i] != wantMD5[i] {
			t.Fatalf("md5 mismatch at byte %d", i)
		}
	}
	if off := binary.LittleEndian.Uint32(res.Data[64+4 : 64+8]); off != 0x10000 {
		t.Fatalf("app0 offset=0x%x want 0x10000", off)
	}

	// Partition profiles retain their matching flash size, unlike the other packaging options.
	comp, pack := splitBoardOptions("esp32c6", map[string]string{
		"FlashSize":       "8M",
		"FlashMode":       "dio",
		"FlashFreq":       "40",
		"PartitionScheme": "huge_app",
	})
	if len(comp) != 2 || comp["PartitionScheme"] != "huge_app" || len(pack) != 4 {
		t.Fatalf("esp32c6 split wrong: comp=%v pack=%v", comp, pack)
	}

	// On ESP32-S3 FlashMode and PSRAM also change compilation.
	compS3, packS3 := splitBoardOptions("esp32s3", map[string]string{
		"FlashSize":       "16M",
		"FlashMode":       "opi",
		"PSRAM":           "opi",
		"PartitionScheme": "huge_app",
	})
	if len(compS3) != 4 || compS3["FlashMode"] != "opi" || compS3["PSRAM"] != "opi" || len(packS3) != 2 {
		t.Fatalf("esp32s3 split wrong: comp=%v pack=%v", compS3, packS3)
	}

	// Full 17-option Arduino IDE default menu + upload-only options + custom FlashSize/PartitionScheme
	// must select a distinct profile even when everything else is default.
	compIDE, packIDE := splitBoardOptions("esp32s3", map[string]string{
		"UploadSpeed":     "115200",
		"UploadMode":      "cdc",
		"EraseFlash":      "all",
		"JTAGAdapter":     "builtin",
		"USBMode":         "hwcdc",
		"CDCOnBoot":       "default",
		"MSCOnBoot":       "default",
		"DFUOnBoot":       "default",
		"PSRAM":           "disabled",
		"CPUFreq":         "240",
		"FlashMode":       "qio",
		"LoopCore":        "1",
		"EventsCore":      "1",
		"DebugLevel":      "none",
		"ZigbeeMode":      "default",
		"FlashSize":       "16M",
		"PartitionScheme": "app3M_fat9M_16MB",
	})
	if len(compIDE) != 2 || compIDE["PartitionScheme"] != packIDE["PartitionScheme"] || len(packIDE) != 2 || packIDE["FlashSize"] != "16M" || packIDE["PartitionScheme"] != "app3M_fat9M_16MB" {
		t.Fatalf("expected custom partition profile, got comp=%v pack=%v", compIDE, packIDE)
	}

	// Verify ESP32-C6 flash_freq encoding (80m=0x00, 20m=0x02) vs ESP32-C5 (80m=0x0f)
	if b, err := encodeESPFlashFreqForChip("esp32c6", "80m"); err != nil || b != 0x00 {
		t.Fatalf("esp32c6 80m=%x err=%v want 0x00", b, err)
	}
	if b, err := encodeESPFlashFreqForChip("esp32c5", "80m"); err != nil || b != 0x0F {
		t.Fatalf("esp32c5 80m=%x err=%v want 0x0f", b, err)
	}
	for _, chip := range []string{"esp32", "esp32s2", "esp32s3", "esp32c3", "esp32c5", "esp32c6"} {
		if _, ok := espChipImageSpecs[chip]; !ok {
			t.Fatalf("missing espChipImageSpecs for %s", chip)
		}
	}
}
