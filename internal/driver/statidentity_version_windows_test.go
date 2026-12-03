// Why: a replacement clang can have the same size and timestamps.
// What: TestStatIdentityNative_RefreshesVersion.
// How: drive the real discovery wrapper with a test-local executable whose
// last byte controls its reported version, and count the launched probes.

package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mk/internal/toolchain"
)

func TestStatIdentityNative_RefreshesVersion(t *testing.T) {
	fixtureDir := t.TempDir()
	const code = `package main

import (
	"fmt"
	"log"
	"os"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	image, err := os.ReadFile(exe)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("clang version 21.0.%c\n", image[len(image)-1])
}
`
	src := filepath.Join(fixtureDir, "main.go")
	if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(fixtureDir, "fixture.exe")
	cmd := exec.Command("go", "build", "-o", fixture, src)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build version fixture: %v\n%s", err, out)
	}
	image, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}

	root := writeTree(t, incPkg("x + 1"))
	for _, tc := range []struct {
		name     string
		recreate bool
	}{{"rewrite", false}, {"recreate", true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			clang := filepath.Join(dir, "clang.exe")
			old := time.Now().Add(-time.Hour).Truncate(time.Second)
			fakeClang(t, clang, string(image)+"1", old)
			launches := 0
			cfg := Config{Root: root, LLVMDir: dir, CacheDir: t.TempDir()}
			cfg.TestHooks.OnProcess = func(tool, class string) {
				if tool == toolchain.NameClang && class == "probe" {
					launches++
				}
			}
			discover := func() *toolchain.Tools {
				t.Helper()
				s, err := NewSession(cfg)
				if err != nil {
					t.Fatal(err)
				}
				s.startTools()
				s.joinTools()
				if s.disc.err != nil {
					t.Fatal(s.disc.err)
				}
				return s.disc.t
			}
			original := discover()
			if original.Version.Line != "clang version 21.0.1" || launches != 1 {
				t.Fatalf("seed version %q after %d launches", original.Version.Line, launches)
			}
			rewriteWithSameWindowsStat(t, clang, string(image)+"2", tc.recreate)
			fresh, err := exec.Command(clang, "--version").Output()
			if err != nil || strings.TrimSpace(string(fresh)) != "clang version 21.0.2" {
				t.Fatalf("fresh version %q, error %v", fresh, err)
			}
			warm := discover()
			if warm.Version.Line != strings.TrimSpace(string(fresh)) || launches != 2 || warm.Identity() == original.Identity() {
				t.Fatalf("same-stat clang: warm %q, fresh %q, launches %d, identity changed %v",
					warm.Version.Line, strings.TrimSpace(string(fresh)), launches, warm.Identity() != original.Identity())
			}
		})
	}
}
