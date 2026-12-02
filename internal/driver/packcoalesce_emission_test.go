// Why: the cold-build pack count matters only if an incremental edit still
// reuses unrelated objects.
// What: TestCoalescePacks_HundredModuleEmission measures actual pack emissions.
// How: build a generated package cold, warm, and after a same-width body edit,
// then compare the edited executable with a separate cold build.

package driver

import (
	"bytes"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

func hundredModulePackFiles() map[string]string {
	files := map[string]string{
		"pkg.mk": manifest(map[string]string{"bins": `[pkg.Bin(name: "app", root: "app", link_script: "", cpu: "", subsystem: "console")]`}),
	}
	var main, wide strings.Builder
	main.WriteString("import wide\n")
	for i := range 98 {
		mod := fmt.Sprintf("m%02d", i)
		fmt.Fprintf(&main, "import %s\n", mod)
		files[mod+"/val.mk"] = fmt.Sprintf("export Val(n: int): int {\n    return n +%% %d\n}\n", i)
	}
	main.WriteString("\nexport Main(sys: &System): int {\n    n := sys.args.Len()\n    var sum := wide.Sum(n)\n")
	var want int
	for i := range 98 {
		fmt.Fprintf(&main, "    sum = sum +%% m%02d.Val(n)\n", i)
		want += 1 + i
	}
	const funcs, steps, perFile = 192, 48, 16
	// Keep the functions reachable but above the compiler's small-inlining cutoff.
	for i := range funcs {
		fmt.Fprintf(&wide, "F%03d(n: int): int {\n    var v := n\n", i)
		for range steps {
			wide.WriteString("    v = v +% n\n")
		}
		fmt.Fprintf(&wide, "    return v +%% %d\n}\n\n", 2000+2*i)
		want += 1 + steps + 2000 + 2*i
		if i%perFile == perFile-1 {
			files[fmt.Sprintf("wide/funcs%02d.mk", i/perFile)] = wide.String()
			wide.Reset()
		}
	}
	wide.WriteString("export Sum(n: int): int {\n    var sum := 0\n")
	for i := range funcs {
		fmt.Fprintf(&wide, "    sum = sum +%% F%03d(n)\n", i)
	}
	wide.WriteString("    return sum\n}\n")
	fmt.Fprintf(&main, "    return sum -%% %d\n}\n", want)
	files["wide/sum.mk"], files["app/main.mk"] = wide.String(), main.String()
	return files
}

func TestCoalescePacks_HundredModuleEmission(t *testing.T) {
	tools := needTools(t)
	for _, tc := range []struct {
		name    string
		profile types.Profile
		backend BackendMode
	}{
		{"LLVM-dev", types.Dev, BackendLLVM},
		{"LLVM-release", types.Release, BackendLLVM},
		{"native-dev", types.Dev, BackendNative},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := hundredModulePackFiles()
			root, out := writeTree(t, base), t.TempDir()
			cfg := Config{Root: root, Target: types.X86_64Windows, Profile: tc.profile, Backend: tc.backend,
				Tools: tools, CacheDir: t.TempDir(), Jobs: 2}
			coldPath, editPath := filepath.Join(out, "cold.exe"), filepath.Join(out, "edit.exe")
			cold := pkBuild(t, cfg, coldPath)
			warm := pkBuild(t, cfg, filepath.Join(out, "warm.exe"))
			if got := warm.r.Trace.PacksEmitted; !slices.Equal(got, []string{"support"}) {
				t.Errorf("unchanged warm build emitted %v, want support only", got)
			}
			if !bytes.Equal(cold.exe, warm.exe) {
				t.Error("unchanged warm executable differs from cold")
			}
			const editFile = "wide/funcs00.mk"
			src := base[editFile]
			edited := strings.Replace(src, "return v +% 2000\n", "return v +% 2001\n", 1)
			if edited == src {
				t.Fatal("body edit did not change the source")
			}
			pkWrite(t, root, map[string]string{editFile: edited})
			edit := pkBuild(t, cfg, editPath)
			c, e := len(cold.r.Trace.PacksEmitted), len(edit.r.Trace.PacksEmitted)
			t.Logf("PacksEmitted including support: cold=%d, one-function edit=%d", c, e)
			if c != len(cold.events) {
				t.Errorf("cold emitted %d of %d packs", c, len(cold.events))
			}
			wide := 0
			for _, event := range cold.events {
				if strings.HasPrefix(event.First, "wide.") && event.Emitted {
					wide++
				}
			}
			if wide == 0 || wide > 3 {
				t.Errorf("cold emitted %d wide packs, want 1..3", wide)
			}
			if e != 2 || !slices.Equal(edit.emittedMods(), []string{"support", "wide"}) {
				t.Errorf("edited build emitted %d packs from %v, want one wide pack and support", e, edit.emittedMods())
			}
			if tc.backend == BackendNative && !slices.ContainsFunc(edit.events, func(e PackEvent) bool {
				return e.Emitted && e.Native && strings.HasPrefix(e.First, "wide.")
			}) {
				t.Error("the edited user pack did not use the native backend")
			}
			cfg.CacheDir = t.TempDir()
			fresh := pkBuild(t, cfg, filepath.Join(out, "fresh.exe"))
			if !bytes.Equal(edit.exe, fresh.exe) {
				t.Error("edited executable differs from a fresh build of the edited source")
			}
			if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
				for want, path := range []string{coldPath, editPath} {
					if _, stderr, status := runExe(t, cfg.Target, path, ""); status != want {
						t.Errorf("run %s: exit %d, want %d (%s)", filepath.Base(path), status, want, stderr)
					}
				}
			}
		})
	}
}
