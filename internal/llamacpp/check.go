package llamacpp

import (
	"context"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"aigate/internal/engine"
)

// checkTimeout bounds one run of the worker to see that it starts here.
var checkTimeout = 5 * time.Second

// checked holds each set of programs' result, so the check runs once.
var checked sync.Map // Paths -> checkResult

type checkResult struct{ err error }

// Usable reports whether the programs at p run on this computer: built for
// its chip, and the worker starts and exits cleanly with --help within 5
// seconds (so a missing library or a damaged copy shows here, not when a
// model is loaded). The result is kept for the rest of the run. The error
// is for the log only: it may name the programs.
func Usable(p Paths) error {
	if v, ok := checked.Load(p); ok {
		return v.(checkResult).err
	}
	err := check(p, goarch)
	v, _ := checked.LoadOrStore(p, checkResult{err})
	return v.(checkResult).err
}

func check(p Paths, arch string) error {
	for _, f := range []string{p.Worker, p.Server} {
		if err := archOK(f, arch); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Worker, "--help")
	cmd.Env = cleanEnv(os.Environ())
	cmd.Dir = filepath.Dir(p.Worker)
	cmd.WaitDelay = time.Second
	engine.Hide(cmd)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("%s --help did not finish within %v", filepath.Base(p.Worker), checkTimeout)
	}
	if err != nil {
		if len(out) > 512 {
			out = out[len(out)-512:]
		}
		return fmt.Errorf("%s --help: %v: %s", filepath.Base(p.Worker), err, out)
	}
	return nil
}

// archOK checks that the program at path is built for arch (a Go GOARCH).
// A file in none of the executable formats (a script) is left to the run.
// A universal Mac program passes if it holds arch.
func archOK(path, arch string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var have []string
	if ff, err := macho.NewFatFile(f); err == nil {
		for _, a := range ff.Arches {
			have = append(have, machoArch(a.Cpu))
		}
	} else if mf, err := macho.NewFile(f); err == nil {
		have = []string{machoArch(mf.Cpu)}
	} else if ef, err := elf.NewFile(f); err == nil {
		have = []string{elfArch(ef.Machine)}
	} else if pf, err := pe.NewFile(f); err == nil {
		have = []string{peArch(pf.Machine)}
	} else {
		return nil
	}
	for _, h := range have {
		if h == arch {
			return nil
		}
	}
	return errors.New(filepath.Base(path) + " is built for " + fmt.Sprint(have) + ", not " + arch)
}

func machoArch(c macho.Cpu) string {
	switch c {
	case macho.CpuArm64:
		return "arm64"
	case macho.CpuAmd64:
		return "amd64"
	}
	return c.String()
}

func elfArch(m elf.Machine) string {
	switch m {
	case elf.EM_AARCH64:
		return "arm64"
	case elf.EM_X86_64:
		return "amd64"
	}
	return m.String()
}

func peArch(m uint16) string {
	switch m {
	case pe.IMAGE_FILE_MACHINE_ARM64:
		return "arm64"
	case pe.IMAGE_FILE_MACHINE_AMD64:
		return "amd64"
	}
	return fmt.Sprintf("pe-%#x", m)
}
