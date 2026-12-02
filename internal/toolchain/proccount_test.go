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
	n := 0
	tl := (&Tools{Clang: realTools(t).Clang}).WithProcessObserver(func(tool, class string) {
		if tool != NameClang || class != "probe" {
			t.Errorf("process event = %s/%s, want clang/probe", tool, class)
		}
		n++
	})
	if dir, err := tl.ResourceDir(context.Background()); err != nil || dir == "" {
		t.Fatalf("resource directory = %q, %v", dir, err)
	}
	if n != 1 {
		t.Errorf("got %d probe launches, want one", n)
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
				j.LTOCacheDir, j.LTOCacheSize = filepath.Join(dir, "thin"), 64<<20
			}
			writeFile(t, in, ir)
			counts := map[string]int{}
			var mu sync.Mutex
			tl := base.WithProcessObserver(func(tool, class string) {
				switch class {
				case "compile", "thin-backend":
					if tool != NameClang {
						t.Errorf("%s ran %q, want clang", class, tool)
					}
				}
				mu.Lock()
				counts[class]++
				mu.Unlock()
			})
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
				want["index-link"], want["thin-backend"] = 1, 1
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
