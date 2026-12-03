// Why: path aliases in LLVM and library discovery must not alter the
// dependencies expected by schedule-only fixtures.
// What: TestWorkspaceMemberJobs_DiscoveryIsolation reruns the fixtures.
// How: give the child a junction in each ambient discovery input in turn.

package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

func workspaceScheduleLLVMDir(t *testing.T) string {
	t.Helper()
	llvm := t.TempDir()
	t.Setenv("MK_LLVM", llvm)
	t.Setenv("SystemRoot", t.TempDir())
	// Pass the directory explicitly so discovery never consults PATH, the
	// installed defaults or a bundle while the fixture plans its schedule.
	return llvm
}

func TestWorkspaceMemberJobs_DiscoveryIsolation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires a Windows directory junction")
	}
	real := t.TempDir()
	if err := os.Mkdir(filepath.Join(real, "System32"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "junction")
	workspaceDiscoveryJunction(t, alias, real)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"MK_LLVM", "PATH", "SystemRoot"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MK_LLVM", "")
			t.Setenv(name, alias)
			cmd := exec.Command(exe, "-test.run", `^(TestWorkspaceMemberJobs_SlowFinish|TestWorkspaceMemberJobs_BuildInputOrder)$`, "-test.timeout=2m")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("scheduler fixtures with a junction in %s: %v\n%s", name, err, out)
			}
		})
	}
}

func workspaceDiscoveryJunction(t *testing.T, alias, target string) {
	t.Helper()
	if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", filepath.Clean(alias), filepath.Clean(target)).CombinedOutput(); err != nil {
		if strings.Contains(strings.ToLower(string(out)), "privilege") {
			t.Skipf("cannot create a directory junction without privilege: %v\n%s", err, out)
		}
		t.Fatalf("create directory junction: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if err := os.Remove(alias); err != nil {
			t.Errorf("remove junction: %v", err)
		}
	})
}

func TestWorkspaceMemberJobs_DiscoveryPlan(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires a Windows directory junction")
	}
	names := []string{"producer", "consumer", "independent"}
	files := map[string]string{
		"pkg.mk": "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"producer\", \"consumer\", \"independent\"],\n)\n",
	}
	for _, name := range names {
		files[name+"/pkg.mk"] = fmt.Sprintf("const Package = pkg.Package(\n    name: %q,\n)\n", name)
		files[name+"/main.mk"] = "export Value(): int {\n    return 0\n}\n"
	}
	ws := writeTree(t, files)
	var roots []string
	for _, name := range names {
		roots = append(roots, filepath.Join(ws, name))
	}
	dir, cwd := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "System32"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "tool-junction")
	inside := filepath.Join(t.TempDir(), "producer-junction")
	workspaceDiscoveryJunction(t, alias, dir)
	workspaceDiscoveryJunction(t, inside, roots[0])
	t.Chdir(cwd)
	t.Setenv("MK_LLVM", "")
	t.Setenv("PATH", dir)
	t.Setenv("LIB", "")
	t.Setenv("SystemRoot", dir)
	cfg := Config{Target: types.X86_64Windows, Jobs: 8, GenView: true}
	for _, env := range []string{"MK_LLVM", "PATH", "LIB", "SystemRoot"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, alias)
			want := make([][]int, len(roots))
			if got := workspaceBuildOrder(cfg, roots); !slices.EqualFunc(got, want, slices.Equal) {
				t.Fatalf("unrelated %s junction: after=%v, want %v", env, got, want)
			}
		})
	}
	t.Run("writes inside resolved directory", func(t *testing.T) {
		t.Setenv("MK_LLVM", inside)
		want := [][]int{nil, {0}, {0}}
		if got := workspaceBuildOrder(cfg, roots); !slices.EqualFunc(got, want, slices.Equal) {
			t.Fatalf("producer view inside LLVM directory: after=%v, want %v", got, want)
		}
	})
}
