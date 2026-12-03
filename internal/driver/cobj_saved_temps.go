// Why: Clang's saved intermediates use the source basename, so separate
// builds in one package directory can otherwise read each other's files.
// What: compileCWithSavedTemps isolates explicit -save-temps jobs.
// How: run Clang in the package root with object-directory mode and a
// private output directory per job in the build's work tree. Keep the
// object and its side files there so Clang records their final paths.

package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"mk/internal/toolchain"
)

func compileCWithSavedTemps(ctx context.Context, tools *toolchain.Tools, j toolchain.CJob, i int, cwd bool) error {
	if i < 0 {
		return tools.CompileC(ctx, j)
	}
	dir := filepath.Dir(j.Output)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory for saved C intermediates: %w", err)
	}

	// The debug unit describes the source, not the preprocessed input.
	// Name it before any user overrides or option terminator.
	flags := []string{"-Xclang", "-main-file-name", "-Xclang", j.Input}
	j.Flags = append(flags, j.Flags...)
	j.Flags[len(flags)+i] = "-save-temps=obj"
	if err := tools.CompileC(ctx, j); err != nil || !cwd {
		return err
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list saved C intermediates: %w", err)
	}
	base := strings.TrimSuffix(filepath.Base(j.Input), filepath.Ext(j.Input))
	for _, e := range entries {
		name := e.Name()
		if name != base+".i" && name != base+".bc" && name != base+".s" {
			continue
		}
		if err := moveFile(filepath.Join(dir, name), filepath.Join(j.WorkDir(), name)); err != nil {
			return fmt.Errorf("publish saved C intermediate %s: %w", name, err)
		}
	}
	return nil
}

// cobjSaveTemps finds the last explicit driver option and reports whether
// it writes in the working directory. Clang expands response and config
// files itself, so options in those files are not visible here.
func cobjSaveTemps(flags []string) (index int, cwd bool) {
	index = -1
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "--":
			return index, cwd
		case "-D", "-U", "-I", "-isystem", "-iquote", "-idirafter", "-include", "-imacros",
			"-Xclang", "-Xassembler", "-Xpreprocessor", "-mllvm", "-o", "-MF", "-MT", "-MQ", "--config":
			i++ // the following argument is an operand, not a driver option
		default:
			opt, value, _ := strings.Cut(flags[i], "=")
			if opt == "-save-temps" || opt == "--save-temps" {
				index, cwd = i, value != "obj"
			}
		}
	}
	return index, cwd
}
