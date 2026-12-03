// Why: Clang's saved intermediates use the source basename, so separate
// builds in one package directory can otherwise read each other's files.
// What: compileCWithSavedTemps isolates explicit -save-temps jobs.
// How: run Clang in the package root with object-directory mode and a private
// output directory. Remap its path in debug information and move only the
// completed outputs to their usual destinations after Clang exits.

package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mk/internal/toolchain"
)

func compileCWithSavedTemps(ctx context.Context, tools *toolchain.Tools, j toolchain.CJob) error {
	i, cwd := cobjSaveTemps(j.Flags)
	if i < 0 {
		return tools.CompileC(ctx, j)
	}
	out := filepath.Dir(j.Output)
	dir, err := os.MkdirTemp(out, "save-")
	if err != nil {
		return fmt.Errorf("create directory for saved C intermediates: %w", err)
	}
	defer os.RemoveAll(dir)

	// Keep the original job's paths and arguments for the cache and depfile.
	// Clang can name the preprocessed input in debug info even though the
	// file it describes is the original C source.
	stage := j
	stage.Output = filepath.Join(dir, filepath.Base(j.Output))
	stage.Flags = slices.Clone(j.Flags)
	stage.Flags[i] = "-save-temps=obj"
	stage.Flags = append(stage.Flags, "-ffile-prefix-map="+dir+"=.")
	if err := tools.CompileC(ctx, stage); err != nil {
		return err
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list saved C intermediates: %w", err)
	}
	base := strings.TrimSuffix(filepath.Base(j.Input), filepath.Ext(j.Input))
	for _, e := range entries {
		name := e.Name()
		dest := out
		if cwd && (name == base+".i" || name == base+".bc" || name == base+".s") {
			dest = j.WorkDir()
		}
		if err := moveFile(filepath.Join(dir, name), filepath.Join(dest, name)); err != nil {
			return fmt.Errorf("place C output %s: %w", name, err)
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
