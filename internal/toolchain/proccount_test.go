// Why: process counts should reflect actual child launches, including
// streaming Clang and each step of a split ThinLTO link.
// What: tests of successful starts, probes, and linker class routing.
// How: use the test executable as a child and cross-link minimal LLVM IR.

package toolchain

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestProcessCount_Starts(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	args := []string{"-test.run=^TestHelperProcess$", "--", "fail"}
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			name      string
			path      string
			cancelled bool
			want      int
		}{
			{"nonzero", self, false, 1},
			{"missing", filepath.Join(t.TempDir(), "missing"), false, 0},
			{"no-tool", "", false, 0},
			{"pre-cancelled", self, true, 0},
		} {
			name := "buffered/"
			if stream {
				name = "streaming/"
			}
			t.Run(name+tc.name, func(t *testing.T) {
				n := 0
				tl := (&Tools{Clang: tc.path}).WithProcessObserver(func(tool, class string) {
					if tool != NameClang || class != "cimport" {
						t.Errorf("process event = %s/%s, want clang/cimport", tool, class)
					}
					n++
				})
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				if tc.cancelled {
					cancel()
				}
				var err error
				if stream {
					_, err = tl.StreamClang(ctx, args, "", func(r io.Reader) error {
						_, err := io.Copy(io.Discard, r)
						return err
					})
				} else {
					_, _, err = tl.RunClang(ctx, args, "")
				}
				var te *ToolError
				if !errors.As(err, &te) || te.Started() != (tc.want == 1) || tc.want == 1 && te.ExitCode != 5 {
					t.Fatalf("unexpected error: %v", err)
				}
				if n != tc.want {
					t.Errorf("got %d process starts, want %d", n, tc.want)
				}
			})
		}
	}
}

func TestProcessCount_Probe(t *testing.T) {
	ctx := context.Background()
	const triple = "x86_64-pc-windows-msvc"
	clang := realTools(t).Clang
	for _, tc := range []struct {
		name string
		run  func(*testing.T, *Tools)
	}{
		{"resource", func(t *testing.T, tl *Tools) {
			if dir, err := tl.ResourceDir(ctx); err != nil || dir == "" {
				t.Fatalf("resource directory = %q, %v", dir, err)
			}
		}},
		{"layout", func(t *testing.T, tl *Tools) {
			if facts, err := tl.Probe(ctx, triple); err != nil || facts.DataLayout == "" {
				t.Fatalf("layout = %q, %v", facts.DataLayout, err)
			}
		}},
		{"cpu-native", func(t *testing.T, tl *Tools) {
			if name, err := tl.ResolveCPU(ctx, triple, CPUNative); err != nil || name == "" || name == CPUNative {
				t.Fatalf("native CPU = %q, %v", name, err)
			}
		}},
		{"cpu-named", func(t *testing.T, tl *Tools) {
			if name, err := tl.ResolveCPU(ctx, triple, "x86-64-v2"); err != nil || name != "x86-64-v2" {
				t.Fatalf("named CPU = %q, %v", name, err)
			}
		}},
		{"cc1-warmup", func(t *testing.T, tl *Tools) {
			j := CompileJob{Triple: triple, Opt: O0}
			tl.WarmCC1(ctx, j)
			tl.WarmCC1(ctx, j)
		}},
		{"thin-cc1-warmup", func(t *testing.T, tl *Tools) {
			tl.WarmThinCC1(ctx, Tuning{})
			tl.WarmThinCC1(ctx, Tuning{})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			// Use a fresh template cache and no process-memo identity so earlier
			// tests cannot remove the first launch from these cases.
			tl := (&Tools{Clang: clang, cc1: newCC1Cache(nil, nil)}).WithProcessObserver(func(tool, class string) {
				if tool != NameClang || class != "probe" {
					t.Errorf("process event = %s/%s, want clang/probe", tool, class)
				}
				n++
			})
			tc.run(t, tl)
			if n != 1 {
				t.Errorf("got %d probe launches, want one", n)
			}
		})
	}
}

func TestProcessCount_CAndAssembly(t *testing.T) {
	base := realTools(t)
	for _, tc := range []struct {
		name, text string
		compile    func(*Tools, context.Context, CJob) error
	}{
		{"code.c", "int count(void) { return 1; }\n", (*Tools).CompileC},
		{"code.s", ".text\n.globl count\ncount:\n    ret\n", (*Tools).CompileAsm},
		{"code.S", "#define RET ret\n.text\n.globl count\ncount:\n    RET\n", (*Tools).CompileAsm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			tl := base.WithProcessObserver(func(tool, class string) {
				if tool != NameClang || class != "compile" {
					t.Errorf("process event = %s/%s, want clang/compile", tool, class)
				}
				n++
			})
			dir := t.TempDir()
			in := filepath.Join(dir, tc.name)
			writeFile(t, in, tc.text)
			j := CJob{Triple: "x86_64-pc-windows-msvc", Input: in, Output: filepath.Join(dir, "code.o")}
			if err := tc.compile(tl, context.Background(), j); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Errorf("got %d compile launches, want one", n)
			}
		})
	}
}

func TestProcessCount_Archive(t *testing.T) {
	ctx := context.Background()
	base := realTools(t)
	const triple = "x86_64-pc-windows-msvc"
	if miss := base.Need(triple); len(miss) != 0 && base.LLVMLib == "" {
		t.Skipf("LLVM lacks a COFF archiver: %v", miss)
	}
	dir := t.TempDir()
	in, obj := filepath.Join(dir, "code.c"), filepath.Join(dir, "code.o")
	writeFile(t, in, "int count(void) { return 1; }\n")
	if err := base.CompileC(ctx, CJob{Triple: triple, Input: in, Output: obj}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		run  func(*Tools, string) error
	}{
		{"static", func(tl *Tools, out string) error {
			return tl.StaticLib(ctx, COFF, []string{obj}, out)
		}},
		{"static-response-file", func(tl *Tools, out string) error {
			old := responseFileAt
			responseFileAt = 0
			defer func() { responseFileAt = old }()
			return tl.StaticLib(ctx, COFF, []string{obj}, out)
		}},
		{"import", func(tl *Tools, out string) error {
			return tl.ImportLib(ctx, "count.dll", []string{"count"}, "x64", out)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, _, _ := base.importLibTool(nil)
			n := 0
			tl := base.WithProcessObserver(func(got, class string) {
				if got != tool || class != "other" {
					t.Errorf("process event = %s/%s, want %s/other", got, class, tool)
				}
				n++
			})
			if err := tc.run(tl, filepath.Join(t.TempDir(), "count.lib")); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Errorf("got %d archive launches, want one", n)
			}
		})
	}
}

func TestProcessCount_Links(t *testing.T) {
	ctx := context.Background()
	base := realTools(t)
	for _, tc := range []struct {
		name, triple, arch string
		lto, pdb, rsp      bool
	}{
		{"COFF", "x86_64-pc-windows-msvc", "", false, false, false},
		{"COFF/PDB", "x86_64-pc-windows-msvc", "", false, true, true},
		{"COFF/ThinLTO", "x86_64-pc-windows-msvc", "", true, false, true},
		{"ELF", "x86_64-unknown-linux-gnu", "", false, false, true},
		{"ELF/AArch64", "aarch64-unknown-linux-gnu", "", false, false, false},
		{"MachO/AArch64", "arm64-apple-macosx11.0.0", "arm64", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if miss := base.Need(tc.triple); len(miss) != 0 {
				t.Skipf("LLVM lacks %v for %s", miss, tc.triple)
			}
			dir := t.TempDir()
			in, obj := filepath.Join(dir, "main.ll"), filepath.Join(dir, "main.o")
			j := LinkJob{Format: FormatOf(tc.triple), MachOArch: tc.arch, Entry: "mk_start",
				Output: filepath.Join(dir, "app"), Objects: []string{obj}, LTO: tc.lto, Debug: tc.pdb}
			ir := "define void @mk_start() { ret void }\n"
			if j.Format == MachO {
				ir, j.Entry = machoMainIR, ""
				tbd := filepath.Join(dir, "libSystem.tbd")
				writeFile(t, tbd, TBD(nil))
				j.Libs = []string{tbd}
			}
			if tc.lto {
				j.LTOCacheDir, j.LTOCacheSize = t.TempDir(), 64<<20
			}
			writeFile(t, in, ir)
			counts := map[string]int{}
			var mu sync.Mutex
			tl := base.WithProcessObserver(func(tool, class string) {
				switch class {
				case "compile", "thin-backend", "probe":
					if tool != NameClang {
						t.Errorf("%s ran %q, want clang", class, tool)
					}
				}
				mu.Lock()
				counts[class]++
				mu.Unlock()
			})
			tl.cc1, tl.Version.Line = newCC1Cache(nil, nil), ""
			if err := tl.Compile(ctx, CompileJob{Triple: tc.triple, Input: in, Output: obj, Opt: O3, LTO: tc.lto, DirectDriver: true}); err != nil {
				t.Fatal(err)
			}
			if tc.rsp {
				old := responseFileAt
				responseFileAt = 0
				t.Cleanup(func() { responseFileAt = old })
			}
			if err := tl.Link(ctx, j); err != nil {
				t.Fatal(err)
			}
			want := map[string]int{"compile": 1, "final-link": 1}
			if tc.lto {
				want["index-link"], want["thin-backend"], want["probe"] = 1, 1, 1
				j.Output = filepath.Join(dir, "warm")
				if err := tl.Link(ctx, j); err != nil {
					t.Fatal(err)
				}
				want["index-link"]++
				want["final-link"]++
			}
			if j.Format == ELF {
				if err := tl.LinkStub(ctx, obj, "libstub.so", "", filepath.Join(dir, "libstub.so")); err != nil {
					t.Fatal(err)
				}
				want["other"] = 1
			}
			if !maps.Equal(counts, want) {
				t.Errorf("process counts = %v, want %v", counts, want)
			}
		})
	}
}
