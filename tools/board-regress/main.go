// Compile one trusted regression project through the real Runner, without
// touching the deployed API, job queues, artifact store or worker processes.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

type project struct {
	FQBN         string
	BoardOptions map[string]string
	Files        map[string]string
	StandardLink bool
	CoreVersion  string
}

func main() {
	base := flag.String("base", "", "prepared Arduino build environment")
	out := flag.String("out", "", "new temporary firmware file")
	flag.Parse()
	if err := compile(*base, *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func compile(base, output string) error {
	var p project
	if err := json.NewDecoder(os.Stdin).Decode(&p); err != nil {
		return err
	}
	input, err := boards.ValidateAndNormalize(p.FQBN, p.BoardOptions, "", p.Files)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(base) || output == "" {
		return errors.New("need an absolute -base and -out path")
	}
	avr := boards.IsAVRChip(input.Spec.Chip)
	if !avr {
		cores, err := os.ReadDir(filepath.Join(base, "data/packages/esp32/hardware/esp32"))
		if err != nil {
			return err
		}
		if len(cores) != 1 || cores[0].Name() != p.CoreVersion {
			return fmt.Errorf("base must contain exactly ESP32 core %q", p.CoreVersion)
		}
	}
	tmp, err := os.MkdirTemp("/dev/shm", "board-regress-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	r, err := compiler.NewRunner(compiler.RunnerConfig{
		BaseDir: base, TmpBase: tmp, RequireTmpfs: true,
		EnableFastPath: true, EnableSplitLink: true, CompileJobs: 1,
		Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true},
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	fw, err := r.Compile(ctx, compiler.CompileInput{
		JobID: "board-regress", Input: input, StandardLink: avr || p.StandardLink,
		OnLogLine: func(line string) { fmt.Fprintln(os.Stderr, line) },
	})
	if fw != nil {
		fmt.Fprintln(os.Stderr, fw.Logs)
	}
	if err != nil {
		return err
	}
	wantExt := ".merged.bin"
	if avr {
		wantExt = ".hex"
	}
	if fw.FirmwareExt != wantExt || len(fw.FirmwareBytes) == 0 ||
		int64(len(fw.FirmwareBytes)) != fw.FirmwareSize ||
		fmt.Sprintf("%x", sha256.Sum256(fw.FirmwareBytes)) != fw.SHA256 {
		return errors.New("unexpected firmware format, length or SHA-256")
	}
	if fw.SplitLink != (!avr && !p.StandardLink) {
		return fmt.Errorf("wrong actual link mode (standard requested=%t, split produced=%t)", p.StandardLink, fw.SplitLink)
	}
	if err := os.WriteFile(output, fw.FirmwareBytes, 0600); err != nil {
		return err
	}
	fw.Logs = ""
	return json.NewEncoder(os.Stdout).Encode(fw)
}
