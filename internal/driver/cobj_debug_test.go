// Why: a cached C object must be byte for byte the object a fresh compile
// of its key gives in any other build's work directory; debug information
// is where a compile writes paths and command lines into the object.
// What: TestCObj_DebugFlagsClassified (which debug flags leave an object
// cached, uncached, or compiled alone) and TestCObj_DebugObjectsPathFree
// (every cached debug flag gives the same object in two work directories,
// on the host and for x86_64-linux, names the source by its real path, and
// passes MK_CACHE_VERIFY).
// How: cobjLookup without a store for the verdicts; for the bytes, one C
// source per flag, compiled twice by compileCObjs into fresh work
// directories and caches, then built twice on one cache with CacheVerify.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

// debugPathFree are the debug information flags measured to give the same
// object wherever the build runs: they are cached.
var debugPathFree = []string{"-g", "-g0", "-g1", "-g2", "-g3", "-ggdb", "-ggdb0", "-ggdb1", "-ggdb2", "-ggdb3", "-glldb", "-gsce",
	"-gline-tables-only", "-gline-directives-only", "-gmlt", "-gdwarf", "-gdwarf-2", "-gdwarf-3", "-gdwarf-4", "-gdwarf-5",
	"-gcodeview", "-gcodeview-ghash", "-gno-codeview-ghash", "-gno-codeview-command-line", "-gcolumn-info", "-gno-column-info", "-gfull", "-gused",
	"-gno-split-dwarf", "-gno-record-command-line", "-gno-record-gcc-switches", "-gz"}

// debugPathBound are the debug information flags whose object names a
// file of the build's work directory or records the command line: they
// compile on the workers but are not cached.
var debugPathBound = []string{"-gsplit-dwarf", "-gsplit-dwarf=single", "-gsplit-dwarf=split", "-grecord-command-line", "-grecord-gcc-switches",
	"-gcodeview-command-line"}

// TestCObj_DebugFlagsClassified: each debug flag's plain verdict (it may
// run on the workers) and modelled verdict (it may be cached); a -g
// spelling that is no debug information flag the key models is neither.
func TestCObj_DebugFlagsClassified(t *testing.T) {
	tools := needTools(t)
	dir := t.TempDir()
	check := func(flags []string, plain, cached bool) {
		t.Helper()
		in := filepath.Join(dir, "x.c")
		j := &cobjJob{in: in, rel: "x.c", src: []byte("int f(void) { return 1; }\n"),
			cj: toolchain.CJob{Triple: "x86_64-pc-windows-msvc", Input: in, Output: filepath.Join(dir, "o", "c0.o"), Dir: dir,
				DepFile: filepath.Join(dir, "o", "c0.d"), Flags: flags}}
		if cobjLookup(j, nil, nil, tools, false) {
			t.Fatalf("%q: a hit without a store", flags)
		}
		if j.plain != plain || j.modelled != cached {
			t.Errorf("%q: plain %v, modelled %v; want %v, %v", flags, j.plain, j.modelled, plain, cached)
		}
	}
	for _, f := range debugPathFree {
		check([]string{"-g", f}, true, true)
	}
	for _, f := range debugPathBound {
		check([]string{"-g", f}, true, false)
		check([]string{f, "-g", "-O2"}, true, false)
	}
	for _, f := range []string{"-gmodules", "-gen-reproducer", "-gcc-toolchain", "-gz=zlib", "-gdwarf-6", "-gdwarf64", "-gdbx", "-gunknown"} {
		check([]string{"-g", f}, false, false)
	}
	// The pair every COFF C compile gets, and a forwarded flag of any other
	// kind.
	check([]string{"-Xclang", "-gno-codeview-command-line", "-Xclang", "-object-file-name=c/x.o", "-g"}, true, true)
	check([]string{"-Xclang", "-gcodeview-command-line", "-g"}, false, false)
	check([]string{"-Xclang", "-object-file-name"}, false, false)
	check([]string{"-Xclang"}, false, false)
}

// TestCObj_DebugObjectsPathFree: one C source per path-free debug flag,
// compiled in two work directories, gives the same objects and keys; each
// object with debug information names its source by the source's own path;
// and a build that hits the cache under MK_CACHE_VERIFY finds every stored
// object equal to a fresh compile.
func TestCObj_DebugObjectsPathFree(t *testing.T) {
	tools := needTools(t)
	targets := []types.Target{HostTarget()}
	if HostTarget().Name != types.X86_64Linux.Name {
		targets = append(targets, types.X86_64Linux)
	}
	for _, target := range targets {
		t.Run(target.Name, func(t *testing.T) {
			if miss := tools.Need(target.LLVMTriple); len(miss) > 0 {
				notRun(t, "the LLVM lacks %v for %s", miss, target.Name)
			}
			var srcs []sameBaseSrc
			for i, f := range debugPathFree {
				srcs = append(srcs, sameBaseSrc{"s" + strconv.Itoa(i), `"-g", "` + f + `"`, i + 1})
			}
			files, _ := sameBasePkg("dbg", srcs)
			dir := writeTree(t, files)
			cacheDir := t.TempDir()
			for round := 0; round < 2; round++ {
				s, err := NewSession(Config{Root: dir, Target: target, Tools: tools, CacheDir: cacheDir, CacheVerify: true})
				if err != nil {
					t.Fatal(err)
				}
				r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(target)))
				if err != nil {
					t.Fatal(err)
				}
				if len(r.Report.Diags) > 0 || len(paths) != 1 {
					t.Fatalf("build %d: %d paths\n%s", round, len(paths), r.Report.Text(r.Sources))
				}
				if round == 0 {
					// Cold both times, on one cache path: std.libc's headers,
					// whose directory is on the command line, are under it.
					cd := filepath.Join(t.TempDir(), "cache")
					a := compileCObjs(t, s, cd, 8)
					if err := os.RemoveAll(cd); err != nil {
						t.Fatal(err)
					}
					b := compileCObjs(t, s, cd, 8)
					if d := sameRun(a, b); d != "" {
						t.Errorf("two work directories: %s", d)
					}
					if a.compiled != len(a.names) || b.compiled != len(b.names) {
						t.Errorf("compiled %d and %d of %d objects, want all", a.compiled, b.compiled, len(a.names))
					}
					checkSourcePaths(t, a, dir, toolchain.FormatOf(target.LLVMTriple) == toolchain.COFF)
				}
			}
			if got := cobjSums(t, cacheDir); got < len(srcs) {
				t.Errorf("%d C objects cached, want at least %d", got, len(srcs))
			}
		})
	}
}

// checkSourcePaths fails unless each C source's object in run holds the
// source's path under the package root dir, but where the flag leaves no
// file information in an object of the target (coff, else ELF): -g0 and
// -ggdb0 everywhere, -gline-directives-only in CodeView and -gcodeview
// in ELF; and -gz, whose sections a Clang built with zlib compresses.
func checkSourcePaths(t *testing.T, run cObjRun, dir string, coff bool) {
	t.Helper()
	for i, f := range debugPathFree {
		if f == "-g0" || f == "-ggdb0" || f == "-gz" || (coff && f == "-gline-directives-only") || (!coff && f == "-gcodeview") {
			continue
		}
		src := filepath.Join(dir, "c", "s"+strconv.Itoa(i), "x.c")
		found := false
		for k, n := range run.names {
			if strings.HasSuffix(n, "/c"+strconv.Itoa(i)+".o") {
				found = true
				if b := run.bytes[k]; !bytes.Contains(b, []byte(src)) && !bytes.Contains(b, []byte(filepath.ToSlash(src))) {
					t.Errorf("%s (%s): the object does not name %s", n, f, src)
				}
			}
		}
		if !found {
			t.Errorf("no object for the source compiled with %s in %q", f, run.names)
		}
	}
}
