// Why: a closed source can change while Windows reports the same stat.
// What: TestStatIdentityCLI_UsesSource and TestStatIdentityCLI_WarmMatchesFresh.
// How: seed a CLI cache, change a dependency without changing its legacy
// stat fields, then compare the result with a fresh CLI cache.

package driver

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func buildStatIdentityCLI(t *testing.T, root, exe string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", exe, "./cmd/mk")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
}

func statIdentityCLI(t *testing.T, root string) string {
	t.Helper()
	exe, err := filepath.Abs(filepath.Join(root, "mk.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(exe); err != nil {
		exe = filepath.Join(t.TempDir(), "mk.exe")
		buildStatIdentityCLI(t, root, exe)
	}
	return exe
}

func TestStatIdentityCLI_UsesSource(t *testing.T) {
	const mod = "module example.com/compiler\n\ngo 1.27\n"
	const main = "cmd/mk/main.go"
	old := writeTree(t, map[string]string{
		"go.mod": mod,
		main:     "package main\nfunc main() { println(\"old compiler\") }\n",
	})
	oldExe := filepath.Join(old, "mk.exe")
	buildStatIdentityCLI(t, old, oldExe)
	image, err := os.ReadFile(oldExe)
	if err != nil {
		t.Fatal(err)
	}

	const want = "current compiler"
	for _, tc := range []struct {
		name     string
		artifact []byte
	}{
		{"stale", image},
		{"invalid", []byte("incomplete executable")},
		{"absent", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{
				"go.mod": mod,
				main:     "package main\nfunc main() { println(\"" + want + "\") }\n",
			})
			if tc.artifact != nil {
				if err := os.WriteFile(filepath.Join(root, "mk.exe"), tc.artifact, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			exe := statIdentityCLI(t, root)
			out, err := exec.Command(exe).CombinedOutput()
			if err != nil || strings.TrimSpace(string(out)) != want {
				t.Fatalf("CLI output %q, error %v, want %q from current sources", out, err, want)
			}
		})
	}
}

func TestStatIdentityCLI_WarmMatchesFresh(t *testing.T) {
	exe := statIdentityCLI(t, "../..")
	const original = "export Value(): int {\n    return 1\n}\n"
	// Change the exported signature so a stale module hit masks a type error
	// in its importer rather than a parse or resolution error in this file.
	next := "export Value(): bool {\n    return true\n}\n"
	originalPadded := original + strings.Repeat("\n", len(next)-len(original))
	for _, tc := range []struct {
		name     string
		recreate bool
	}{
		{"rewrite", false},
		{"recreate", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{
				"pkg.mk":       manifest(nil),
				"dep/value.mk": originalPadded,
				"app/use.mk":   "import dep\n\nexport Use(): int {\n    return dep.Value()\n}\n",
			})
			ageTreeFiles(t, root, time.Now().Add(-time.Hour))
			check := func(cache string) ([]byte, int) {
				t.Helper()
				cmd := exec.Command(exe, "check", "-j", "2", "-json", root)
				cmd.Env = append(os.Environ(), "MK_CACHE="+cache, "MK_STD=", "MK_CACHE_VERIFY=")
				out, err := cmd.CombinedOutput()
				var exit *exec.ExitError
				switch {
				case err == nil:
					return out, 0
				case errors.As(err, &exit):
					return out, exit.ExitCode()
				default:
					t.Fatal(err)
					return nil, -1
				}
			}
			warmCache := t.TempDir()
			for range 2 {
				if out, status := check(warmCache); status != 0 {
					t.Fatalf("seed check exited %d: %s", status, out)
				}
			}
			rewriteWithSameWindowsStat(t, filepath.Join(root, "dep", "value.mk"), next, tc.recreate)

			warm, warmStatus := check(warmCache)
			fresh, freshStatus := check(t.TempDir())
			if freshStatus != 1 || !bytes.Contains(fresh, []byte(`"E0301"`)) {
				t.Fatalf("fresh check exited %d, want E0301 and exit 1: %s", freshStatus, fresh)
			}
			if warmStatus != freshStatus || !bytes.Equal(warm, fresh) {
				t.Fatalf("warm check exited %d: %s\nfresh check exited %d: %s", warmStatus, warm, freshStatus, fresh)
			}
		})
	}
}

func rewriteWithSameWindowsStat(t *testing.T, path, text string, recreate bool) {
	t.Helper()
	stat := func() os.FileInfo {
		t.Helper()
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	before := stat()
	attrs := before.Sys().(*syscall.Win32FileAttributeData)
	if recreate {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create-time tunnelling is not enabled on every volume. Set the same
	// value explicitly when needed so the old stat comparison always hits.
	if stat().Sys().(*syscall.Win32FileAttributeData).CreationTime != attrs.CreationTime {
		name, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		const fileWriteAttributes = 0x100
		h, err := syscall.CreateFile(name, fileWriteAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		err = syscall.SetFileTime(h, &attrs.CreationTime, nil, nil)
		closeErr := syscall.CloseHandle(h)
		if err != nil || closeErr != nil {
			t.Fatal(errors.Join(err, closeErr))
		}
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after := stat()
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) ||
		after.Sys().(*syscall.Win32FileAttributeData).CreationTime != attrs.CreationTime {
		t.Fatal("rewrite changed size, last-write time or creation time")
	}
}
