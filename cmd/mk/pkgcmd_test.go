// Why: the package commands register themselves outside main.go's table, so
// this checks that the command line reaches them.
// What: TestPkgCommandsRegistered.
// How: each command with wrong arguments exits 2; mk new and mk tree run on a
// fresh package. Their logic is tested in internal/driver (pkgcmd_test.go).

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPkgCommandsRegistered: the package commands register themselves (no
// row in main.go's table) and take their arguments; their logic is tested in
// internal/driver (pkgcmd_test.go).
func TestPkgCommandsRegistered(t *testing.T) {
	for _, args := range [][]string{{"new"}, {"install"}, {"remove"}, {"why"}, {"tree", "a", "b"}, {"update", "a", "b", "c"}} {
		if st, _, errOut := mk(args...); st != 2 || errOut == "" {
			t.Errorf("mk %s: status %d stderr %q", strings.Join(args, " "), st, errOut)
		}
	}
	dir := t.TempDir()
	t.Chdir(dir)
	st, out, errOut := mk("new", "hello")
	if st != 0 || !strings.Contains(out, "created") {
		t.Fatalf("mk new: %d %q %q", st, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "hello", "src", "main.mk")); err != nil {
		t.Error(err)
	}
	if st, out, _ := mk("tree", filepath.Join(dir, "hello")); st != 0 || strings.TrimSpace(out) != "hello" {
		t.Errorf("mk tree: %d %q", st, out)
	}
}

func TestLocalPkgCommandsAndCollectionsCLI(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	// mk new --lib units
	if st, out, errOut := mk("new", "--lib", "units"); st != 0 || !strings.Contains(out, "created") {
		t.Fatalf("mk new --lib: %d %q %q", st, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "units", "units.mk")); err != nil {
		t.Fatalf("missing units.mk: %v", err)
	}

	// mk new app && mk install ../units
	if st, _, errOut := mk("new", "app"); st != 0 {
		t.Fatalf("mk new app: %d %q", st, errOut)
	}
	appDir := filepath.Join(dir, "app")
	t.Chdir(appDir)
	if st, out, errOut := mk("install", "--offline", "../units"); st != 0 || !strings.Contains(out, "added units (../units)") {
		t.Fatalf("mk install ../units: %d %q %q", st, out, errOut)
	}

	// Collection setup + --collection flag for mk install & mk check
	colDir := filepath.Join(dir, "teamlibs")
	if err := os.MkdirAll(filepath.Join(colDir, "helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colDir, "helper", "pkg.mk"), []byte("const Package = pkg.Package(name: \"helper\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colDir, "helper", "helper.mk"), []byte("export Val(): int {\n    return 42\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, out, errOut := mk("install", "--collection", "team="+colDir, "team:helper"); st != 0 || !strings.Contains(out, "added helper (team:helper)") {
		t.Fatalf("mk install team:helper: %d %q %q", st, out, errOut)
	}
	if st, _, errOut := mk("check", "--offline", "--collection", "team="+colDir); st != 0 {
		t.Fatalf("mk check with --collection: %d %q", st, errOut)
	}
	t.Setenv("MK_COLLECTIONS", "team="+colDir)

	// mk kits with MK_KITS
	kitsDir := filepath.Join(dir, "kits")
	if err := os.MkdirAll(filepath.Join(kitsDir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kitsDir, "web", "pkg.mk"), []byte("const Package = pkg.Package(name: \"web\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MK_KITS", kitsDir)
	if st, out, errOut := mk("kits"); st != 0 || !strings.Contains(out, "web") {
		t.Fatalf("mk kits: %d %q %q", st, out, errOut)
	}
	if st, out, errOut := mk("kits", "--json"); st != 0 || !strings.Contains(out, `"name": "web"`) {
		t.Fatalf("mk kits --json: %d %q %q", st, out, errOut)
	}
	if st, out, errOut := mk("install", "--kit", "web"); st != 0 || !strings.Contains(out, "added web (kit:web)") {
		t.Fatalf("mk install --kit web: %d %q %q", st, out, errOut)
	}
}
