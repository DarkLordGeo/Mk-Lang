// Why: a closed std dependency can change without notifying the editor.
// What: TestLSPStatIdentity_ClosedModuleWithoutWatcher.
// How: browse an importer, warm the dependency's module cache, and compare
// diagnostics after a same-stat rewrite with those from a fresh server.

package lsp

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLSPStatIdentity_ClosedModuleWithoutWatcher(t *testing.T) {
	std := t.TempDir()
	const src = "../../std"
	must(t, fs.WalkDir(os.DirFS(src), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if ext := filepath.Ext(rel); ext != ".mk" && ext != ".def" {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(src, rel))
		if err != nil {
			return err
		}
		return writeStatIdentitySource(std, rel, string(b))
	}))

	const use = "import std.identitydep\n\nexport Use(): int {\n    return identitydep.Value()\n}\n"
	const original = "export Value(): int {\n    return 1\n}\n"
	const next = "export Value(): bool {\n    return true\n}\n"
	app := filepath.Join(std, "identityuse", "use.mk")
	dep := filepath.Join(std, "identitydep", "value.mk")
	must(t, writeStatIdentitySource(std, "identityuse/use.mk", use))
	must(t, writeStatIdentitySource(std, "identitydep/value.mk", original+strings.Repeat("\n", len(next)-len(original))))
	old := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(dep, old, old))

	server := func() *Server {
		s := newServer(io.Discard, Options{StdDir: std, CacheDir: t.TempDir(), Jobs: 2})
		s.docs.open(pathURI(app), app, 1, use)
		return s
	}
	s := server()
	r := s.rootOfPath(app)
	for range 3 {
		if got := s.checkRoot(r).byFile[pathKey(app)]; len(got) != 0 {
			t.Fatalf("seed check: %+v", got)
		}
	}
	sess, _, err := s.sessionWith(r, false, false)
	must(t, err)
	if res := sess.Check(); !slices.Contains(res.Trace.ModulesFromCache, "std.identitydep") {
		t.Fatalf("closed dependency was not a warm module hit: %v", res.Trace.ModulesFromCache)
	}

	before, err := os.Stat(dep)
	must(t, err)
	must(t, os.WriteFile(dep, []byte(next), 0o644))
	must(t, os.Chtimes(dep, before.ModTime(), before.ModTime()))
	after, err := os.Stat(dep)
	must(t, err)
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) ||
		after.Sys().(*syscall.Win32FileAttributeData).CreationTime != before.Sys().(*syscall.Win32FileAttributeData).CreationTime {
		t.Fatal("rewrite changed size, last-write time or creation time")
	}

	messages := func(s *Server) []string {
		var out []string
		for _, d := range s.checkRoot(s.rootOfPath(app)).byFile[pathKey(app)] {
			out = append(out, d.Code+" "+d.Message)
		}
		return out
	}
	warm, fresh := messages(s), messages(server())
	if len(fresh) != 1 || !strings.HasPrefix(fresh[0], "E0301 ") || !slices.Equal(warm, fresh) {
		t.Fatalf("warm diagnostics %q, fresh diagnostics %q (want both to report E0301)", warm, fresh)
	}
}

func writeStatIdentitySource(root, rel, text string) error {
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return writeFile(p, text)
}
