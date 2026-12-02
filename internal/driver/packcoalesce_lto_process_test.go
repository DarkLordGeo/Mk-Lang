// Why: fewer bitcode packs matter only if cold builds launch fewer tools
// and editing a leaf still reuses unrelated packs and backends.
// What: TestCoalescePacks_COFFThinLTOProcesses counts actual clang launches.
// How: build 300 user modules cold, warm and after one body edit at two
// worker counts, and compare the executables.

package driver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mk/internal/types"
)

func coffThinLTOProcessFiles() map[string]string {
	files := map[string]string{
		"pkg.mk": manifest(map[string]string{"bins": `[pkg.Bin(name: "app", root: "app", link_script: "", cpu: "", subsystem: "console")]`}),
	}
	const shared, leaves = 12, 287
	for i := range shared {
		files[fmt.Sprintf("lib%02d/seed.mk", i)] = fmt.Sprintf("export Seed(n: int): int {\n    return n +%% %d\n}\n", i)
	}
	var main, calls strings.Builder
	want := 0
	for i := range leaves {
		lib, leaf := fmt.Sprintf("lib%02d", i%shared), fmt.Sprintf("leaf%03d", i)
		fmt.Fprintf(&main, "import %s\n", leaf)
		fmt.Fprintf(&calls, "    sum += %s.Value(n)\n", leaf)
		// Keep Value bigger than a trivial leaf inline candidate.
		const steps = 16
		files[leaf+"/value.mk"] = fmt.Sprintf(`import %s

export Value(n: int): int {
    x := %s.Seed(n)
    var v := x
%s    return v +%% %d
}
`, lib, lib, strings.Repeat("    v = v +% x\n", steps), 1000+i)
		want += (1+i%shared)*(steps+1) + 1000 + i
	}
	fmt.Fprintf(&main, "\nexport Main(sys: &System): int {\n    n := sys.args.Len()\n    var sum := 0\n%s    return sum -%% %d\n}\n", calls.String(), want)
	files["app/main.mk"] = main.String()
	return files
}

func TestCoalescePacks_COFFThinLTOProcesses(t *testing.T) {
	skipUnderCacheVerify(t)
	tools := needTools(t)
	files := coffThinLTOProcessFiles()
	root, out := writeTree(t, files), t.TempDir()
	const editFile = "leaf200/value.mk"
	base := files[editFile]
	edit := strings.Replace(base, "return v +% 1200\n", "return v +% 1201\n", 1)
	if edit == base {
		t.Fatal("edit did not change the function body")
	}
	var firstCold, firstEdit processCountRun
	for _, jobs := range []int{2, 8} {
		t.Run(fmt.Sprintf("jobs-%d", jobs), func(t *testing.T) {
			cfg := Config{Root: root, Tools: tools, Target: types.X86_64Windows, Profile: types.Release,
				CacheDir: t.TempDir(), Jobs: jobs}
			pkWrite(t, root, map[string]string{editFile: base})
			cold := buildProcessCount(t, cfg, true, true)
			warm := buildProcessCount(t, cfg, true, true)
			pkWrite(t, root, map[string]string{editFile: edit})
			edited := buildProcessCount(t, cfg, true, true)
			cold.log(t, "cold")
			warm.log(t, "warm")
			edited.log(t, "one-function edit")
			if c, b := cold.counts["compile"], cold.counts["thin-backend"]; c != len(cold.packs) || b != c-1 ||
				cold.counts["index-link"] != 1 || cold.counts["final-link"] != 1 {
				t.Errorf("cold counts %v for %d packs, want one compile and one backend per bitcode pack, plus the native support compile", cold.counts, len(cold.packs))
			}
			if c := cold.counts["compile"]; c >= 21 {
				t.Errorf("cold build started %d compiles, want fewer than 21", c)
			}
			if len(warm.counts) != 0 || !bytes.Equal(cold.exe, warm.exe) {
				t.Errorf("unchanged warm build launched tools or changed the executable: %v", warm.counts)
			}
			if c, b := edited.counts["compile"], edited.counts["thin-backend"]; c < 1 || c > 2 || b < 1 || b >= cold.counts["thin-backend"] ||
				edited.counts["index-link"] != 1 || edited.counts["final-link"] != 1 {
				t.Errorf("one function edit failed to reuse unrelated packs or backends: %v", edited.counts)
			}
			if jobs == 2 {
				firstCold, firstEdit = cold, edited
				return
			}
			for _, pair := range [][2]processCountRun{{firstCold, cold}, {firstEdit, edited}} {
				a, b := pair[0], pair[1]
				if !bytes.Equal(a.exe, b.exe) || len(a.packs) != len(b.packs) ||
					a.counts["compile"] != b.counts["compile"] || a.counts["thin-backend"] != b.counts["thin-backend"] {
					t.Error("executable, pack count or clang launch count depends on Jobs")
				}
				for name, ev := range a.packs {
					if other, ok := b.packs[name]; !ok || ev.Obj != other.Obj {
						t.Errorf("object key for %s depends on Jobs", name)
					}
				}
			}
			cfg.CacheDir = t.TempDir()
			fresh := buildProcessCount(t, cfg, true, true)
			if !bytes.Equal(edited.exe, fresh.exe) {
				t.Error("warm edit and cold edited build produced different executables")
			}
			if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
				for want, run := range []processCountRun{cold, edited} {
					path := filepath.Join(out, fmt.Sprintf("status-%d.exe", want))
					if err := os.WriteFile(path, run.exe, 0o755); err != nil {
						t.Fatal(err)
					}
					if stdout, stderr, status := runExe(t, cfg.Target, path, ""); status != want || stdout != "" || stderr != "" {
						t.Errorf("exit %d, want %d (stdout %q, stderr %q)", status, want, stdout, stderr)
					}
				}
			}
		})
	}
}
