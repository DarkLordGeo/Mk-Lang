// Why: an edit to a native-capable body should not start Clang just because
// another member of its module uses inline asm.
// What: TestCoalescePacks_NativeAsmEditIsolation checks a large hybrid module.
// How: edit plain and asm bodies separately in a warm cache, count compile
// processes and pack emissions, and run each executable on matching hosts.

package driver

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"mk/internal/iface"
	"mk/internal/source"
	"mk/internal/types"
)

// nativeAsmCutNeighbors finds a fine cut that a dev super-pack ignores.
// It returns the function before that cut, the cut's own function, and the
// function after it. The first two are in the same fine pack.
func nativeAsmCutNeighbors(t *testing.T) (before, at, after int) {
	t.Helper()
	type entry struct {
		i    int
		hash source.Hash
	}
	ordered := make([]entry, 192)
	h := new(iface.Hasher)
	for i := range ordered {
		ordered[i] = entry{i, h.InstanceName(types.ItemKey("wide", fmt.Sprintf("F%03d", i)), nil)}
	}
	slices.SortFunc(ordered, func(a, b entry) int { return a.hash.Compare(b.hash) })
	for j := 1; j < len(ordered)-1; j++ {
		k := ordered[j].hash
		if iface.PackCutAfter(k) && binary.BigEndian.Uint64(k[24:])%(8*iface.PackCutModulus) != 0 &&
			!iface.PackCutAfter(ordered[j-1].hash) {
			return ordered[j-1].i, ordered[j].i, ordered[j+1].i
		}
	}
	t.Fatal("no adjacent functions separated by a fine cut but not a super-pack cut")
	return 0, 0, 0
}

func TestCoalescePacks_NativeAsmEditIsolation(t *testing.T) {
	const asm = `    unsafe "the asm only changes its output register" {
        asm("add {v}, 0", v: inout(reg) v, options(pure, nomem, nostack))
    }
`
	fileOf := func(i int) string { return fmt.Sprintf("wide/funcs%02d.mk", i/16) }
	before, at, after := nativeAsmCutNeighbors(t)
	for _, tc := range []struct {
		name  string
		asm   []int
		plain int
	}{
		{"across-fine-cut", []int{at}, after},
		{"inside-fine-pack-with-two-asm-members", []int{at, after}, before},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := hundredModulePackFiles()
			files["pkg.mk"] = manifest(map[string]string{
				"bins":           `[pkg.Bin(name: "app", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
				"unsafe_modules": `["wide"]`,
			})
			for _, i := range tc.asm {
				file := fileOf(i)
				prefix := fmt.Sprintf("F%03d(n: int): int {\n    var v := n\n", i)
				edited := strings.Replace(files[file], prefix, prefix+asm, 1)
				if edited == files[file] {
					t.Fatalf("no asm inserted into F%03d", i)
				}
				files[file] = edited
			}
			t.Logf("plain edit in F%03d, asm in %v", tc.plain, tc.asm)
			root, out := writeTree(t, files), t.TempDir()
			var compiles atomic.Int64
			cfg := Config{Root: root, Target: types.X86_64Windows, Profile: types.Dev, Backend: BackendNative,
				Tools: needTools(t), CacheDir: t.TempDir(), Jobs: 2, TestHooks: TestHooks{
					OnProcess: func(_ string, class string) {
						if class == "compile" {
							compiles.Add(1)
						}
					},
				},
			}
			build := func(step string, wantExit int) (pkRun, []PackEvent, int64) {
				t.Helper()
				compiles.Store(0)
				path := filepath.Join(out, step+".exe")
				run := pkBuild(t, cfg, path)
				if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
					if _, stderr, exit := runExe(t, cfg.Target, path, ""); exit != wantExit {
						t.Fatalf("%s ran with exit=%d, want %d (%s)", step, exit, wantExit, stderr)
					}
				}
				var emitted []PackEvent
				for _, e := range run.events {
					if e.Emitted && strings.HasPrefix(e.First, "wide.") {
						emitted = append(emitted, e)
					}
				}
				n := compiles.Load()
				t.Logf("%s: %d Clang compiles, %d wide emissions %+v", step, n, len(emitted), emitted)
				return run, emitted, n
			}
			_, cold, _ := build("cold", 0)
			if !slices.ContainsFunc(cold, func(e PackEvent) bool { return e.FallbackReason == "inline asm" }) {
				t.Fatal("cold build did not emit live asm through LLVM")
			}

			edit := func(file, old, new string) {
				t.Helper()
				edited := strings.Replace(files[file], old, new, 1)
				if edited == files[file] {
					t.Fatalf("no edit in %s", file)
				}
				files[file] = edited
				pkWrite(t, root, map[string]string{file: edited})
			}
			literal := 2000 + 2*tc.plain
			edit(fileOf(tc.plain), fmt.Sprintf("return v +%% %d\n", literal), fmt.Sprintf("return v +%% %d\n", literal+1))
			_, plain, clang := build("plain-edit", 1)
			if clang != 0 || len(plain) != 1 || !plain[0].Native {
				t.Errorf("plain edit got %d Clang compiles and %+v, want one native wide emission and zero Clang compiles", clang, plain)
			}

			edit(fileOf(at), "add {v}, 0", "add {v}, 1")
			run, asmEdit, clang := build("asm-edit", 2)
			if clang != 1 || len(asmEdit) != 1 || asmEdit[0].FallbackReason != "inline asm" {
				t.Errorf("asm edit got %d Clang compiles and %+v, want one inline asm fallback", clang, asmEdit)
			}
			pkVerify(t, cfg, filepath.Join(out, "verified.exe"), run.exe)
		})
	}
}
