// Why: a cached C object must be the object a fresh compile of its key
// gives in any build, but each build compiles in its own work directory,
// and debug information is where Clang writes paths and command lines
// into an object: CodeView names the object by its output path (S_OBJNAME)
// and may record the compiler's command line, split DWARF names its .dwo
// file by its path, and -grecord-command-line records the command line in
// DWARF.
// What: cobjDebugFlags, the debug information flags a C object's key
// models (plainFlag) and whether each leaves the object free of the work
// directory; cobjDebugPathFree, which clears a command line for KindCObj;
// cobjReproFlags, which every C compile gets so a CodeView object names
// neither the work directory nor the command line; and cobjReproOperand,
// by which cobjSearchDirs reads those.
// How: measured with Clang 21 by compiling one source in two directories,
// with cobjReproFlags, for x86_64 Windows, x86_64 and AArch64 Linux and
// AArch64 macOS: each flag marked path-free, after -g, gives the same
// object in both. -gsplit-dwarf does not on Linux nor with -gdwarf on
// Windows, -grecord-gcc-switches does not on Linux and macOS; such a flag
// leaves the object uncached on every target. TestCObj_DebugObjectsPathFree
// keeps the measurement for the host and x86_64-linux.

package driver

import (
	"path"
	"strings"
)

// cobjDebugFlags are the debug information flags (-g...) a C object's key
// models, each with whether its object holds no path of the build's work
// directory. -gsplit-dwarf in every form names the .dwo by the object's
// path, and the cache would hold no .dwo; -grecord-command-line and
// -grecord-gcc-switches record the command line, which names the output
// and the dependency file; -gcodeview-command-line asks for the same in
// CodeView, which cobjReproFlags overrides, and is left uncached since a
// Clang that read the two in another order would record it. Such a flag
// compiles on the workers, since what it writes is named after the
// object, but its object is not cached. A -g spelling not listed
// (-gmodules, -gz=, -gen-reproducer, -gcc-toolchain) is not plain.
var cobjDebugFlags = map[string]bool{
	"-g": true, "-g0": true, "-g1": true, "-g2": true, "-g3": true,
	"-ggdb": true, "-ggdb0": true, "-ggdb1": true, "-ggdb2": true, "-ggdb3": true, "-glldb": true, "-gsce": true,
	"-gline-tables-only": true, "-gline-directives-only": true, "-gmlt": true,
	"-gdwarf": true, "-gdwarf-2": true, "-gdwarf-3": true, "-gdwarf-4": true, "-gdwarf-5": true,
	"-gcodeview": true, "-gcodeview-ghash": true, "-gno-codeview-ghash": true, "-gno-codeview-command-line": true,
	"-gcolumn-info": true, "-gno-column-info": true, "-gfull": true, "-gused": true, "-gz": true,
	"-gno-split-dwarf": true, "-gno-record-command-line": true, "-gno-record-gcc-switches": true,

	"-gsplit-dwarf": false, "-gsplit-dwarf=single": false, "-gsplit-dwarf=split": false,
	"-grecord-command-line": false, "-grecord-gcc-switches": false, "-gcodeview-command-line": false,
}

// cobjDebugPathFree reports whether no flag of args is a debug information
// flag whose object holds a path of the build's work directory
// (cobjDebugFlags): an object compiled with one is not cached. A flag of
// any other kind is plainFlag's to judge.
func cobjDebugPathFree(args []string) bool {
	for _, a := range args {
		if free, ok := cobjDebugFlags[a]; ok && !free {
			return false
		}
	}
	return true
}

// cobjReproFlags are the flags every C compile gets before the bin's and
// the manifest's: Clang's cc1 options that keep the command line out of
// CodeView and name the object in it by rel, the source's package-relative
// path with .o for its extension (mk_shim.o for the shim, whose rel is
// ""), in place of the output's path in the build's work directory. The
// source's own path stays as given, so a debugger finds it. They pass
// through -Xclang, since the driver's spellings warn when no debug
// information is asked for; DWARF ignores them.
func cobjReproFlags(rel string) []string {
	name := "mk_shim.o"
	if rel != "" {
		name = strings.TrimSuffix(rel, path.Ext(rel)) + ".o"
	}
	return []string{"-Xclang", "-gno-codeview-command-line", "-Xclang", "-object-file-name=" + name}
}

// cobjReproOperand reports whether op, the operand of an -Xclang, is one
// cobjReproFlags passes: it acts through its text alone, which the key
// holds.
func cobjReproOperand(op string) bool {
	return op == "-gno-codeview-command-line" || strings.HasPrefix(op, "-object-file-name=")
}
