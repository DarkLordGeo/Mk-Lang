// Why: a closed std file can change without notifying the editor.
// What: Windows std-browser module-cache, references and root tests.
// How: rewrite closed std files without changing their stats or sending
// watcher events, then compare warm answers with a fresh server's.

package lsp

import (
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLSPStatIdentity_ClosedModuleWithoutWatcher(t *testing.T) {
	std := copyStatIdentityStd(t)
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

	rewriteStatIdentitySource(t, dep, next)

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

func TestLSPStatIdentity_StdReferences(t *testing.T) {
	std := copyStatIdentityStd(t)
	const use = "export Value(): int {\n    return 1\n}\n\nexport Other(): int {\n    return 2\n}\n\nexport Use(): int {\n    return Value()\n}\n"
	const original = "export Pick(): int {\n    return Value()\n}\n"
	next := strings.Replace(original, "Value()", "Other()", 1)
	for _, mod := range []string{"servercache", "sharedcache"} {
		t.Run(mod, func(t *testing.T) {
			app := filepath.Join(std, mod, "open.mk")
			dep := filepath.Join(std, mod, "closed.mk")
			must(t, writeStatIdentitySource(std, mod+"/open.mk", use))
			must(t, writeStatIdentitySource(std, mod+"/closed.mk", original))
			aged := time.Now().Add(-time.Hour).Truncate(time.Second)
			must(t, os.Chtimes(dep, aged, aged))
			server := func() *Server {
				s := newServer(io.Discard, Options{StdDir: std, CacheDir: t.TempDir(), Jobs: 2})
				s.docs.open(pathURI(app), app, 1, use)
				r := s.rootOfPath(app)
				if got := s.checkRoot(r).byFile[pathKey(app)]; len(got) != 0 || r.full == nil {
					t.Fatalf("seed check: %+v (full=%v)", got, r.full != nil)
				}
				return s
			}
			line, col := lineOf(t, use, "return Value()")
			p := referenceParams{textDocumentPositionParams: textDocumentPositionParams{
				TextDocument: textDocumentIdentifier{URI: pathURI(app)},
				Position:     Position{line, col + len("return ")},
			}}
			refs := func(s *Server) []Location {
				t.Helper()
				got, err := s.references(p)
				if err != nil {
					t.Fatalf("references: %v", err)
				}
				return got.([]Location)
			}
			s := server()
			got := refs(s)
			for _, path := range []string{app, dep} {
				if !slices.ContainsFunc(got, func(l Location) bool { return l.URI == pathURI(path) }) {
					t.Fatalf("original references do not include %s: %+v", path, got)
				}
			}
			if len(got) != 2 {
				t.Fatalf("want exactly two original references, got %+v", got)
			}
			k := pathKey(dep)
			t.Cleanup(func() { globalStdFiles.Delete(k) })
			if _, ok := globalStdFiles.Load(k); !ok || s.files.m[k] == nil {
				t.Fatal("both scan caches must hold the closed file before the edit")
			}
			// Leave only the cache this case exercises.
			if mod == "servercache" {
				globalStdFiles.Delete(k)
			} else {
				delete(s.files.m, k)
			}
			rewriteStatIdentitySource(t, dep, next)

			warm := refs(s)
			globalStdFiles.Delete(k)
			fresh := refs(server())
			if len(fresh) != 1 || fresh[0].URI != pathURI(app) || !slices.Equal(warm, fresh) {
				t.Fatalf("same-stat closed Value() -> Other(): warm references=%+v, fresh references=%+v", warm, fresh)
			}
		})
	}
}

func TestLSPStatIdentity_StdRootManifest(t *testing.T) {
	std := copyStatIdentityStd(t)
	manifest := filepath.Join(std, "pkg.mk")
	raw, err := os.ReadFile(manifest)
	must(t, err)
	stdManifest := string(raw)
	appManifest := strings.Replace(stdManifest, `name: "std"`, `name: "app"`, 1)
	if appManifest == stdManifest {
		t.Fatal("std manifest does not name std")
	}
	const use = "import std.identitydep\n\nexport Use(): int {\n    return identitydep.Value()\n}\n"
	app := filepath.Join(std, "identityuse", "use.mk")
	must(t, writeStatIdentitySource(std, "identityuse/use.mk", use))
	must(t, writeStatIdentitySource(std, "identitydep/value.mk", "export Value(): int {\n    return 1\n}\n"))
	old := time.Now().Add(-time.Hour).Truncate(time.Second)

	for _, tc := range []struct {
		name, before, after string
		wantStd             int8
	}{
		{"std_to_app", stdManifest, appManifest, 0},
		{"app_to_std", appManifest, stdManifest, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			must(t, writeFile(manifest, tc.before))
			must(t, os.Chtimes(manifest, old, old))
			fi, err := os.Stat(manifest)
			must(t, err)
			memoKey := pathKey(std) + "\x00" + fi.ModTime().String()
			t.Cleanup(func() { stdManifests.Delete(memoKey) })
			server := func() *Server {
				s := newServer(io.Discard, Options{CacheDir: t.TempDir(), Jobs: 2})
				s.docs.open(pathURI(app), app, 1, use)
				return s
			}
			s := server()
			initial := s.rootOfPath(app)
			if got := s.checkRoot(initial).byFile; initial.std != 1-tc.wantStd || (len(got) == 0) != (initial.std == 1) {
				t.Fatalf("initial root std=%d with %d diagnostic files", initial.std, len(got))
			}

			rewriteStatIdentitySource(t, manifest, tc.after)
			warm := s.rootOfPath(app)
			warmDiags := s.checkRoot(warm).byFile
			// A new server in the same process would share the memo.
			stdManifests.Delete(memoKey)
			fresh := server()
			cold := fresh.rootOfPath(app)
			coldDiags := fresh.checkRoot(cold).byFile
			if cold.std != tc.wantStd || (len(coldDiags) == 0) != (tc.wantStd == 1) {
				t.Fatalf("want fresh root std=%d, got std=%d with %d diagnostic files", tc.wantStd, cold.std, len(coldDiags))
			}
			// Compare the diagnostics themselves, not links into each server's cache.
			sameDiags := maps.EqualFunc(warmDiags, coldDiags, func(a, b []lspDiagnostic) bool {
				return slices.EqualFunc(a, b, func(a, b lspDiagnostic) bool {
					return a.Code == b.Code && a.Message == b.Message && a.Range == b.Range
				})
			})
			if warm.key != cold.key || !sameDiags {
				t.Fatalf("warm root std=%d with %d diagnostic files, fresh root std=%d with %d diagnostic files",
					warm.std, len(warmDiags), cold.std, len(coldDiags))
			}
		})
	}
}

func copyStatIdentityStd(t *testing.T) string {
	t.Helper()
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
	return std
}

func rewriteStatIdentitySource(t *testing.T, path, text string) {
	t.Helper()
	before, err := os.Stat(path)
	must(t, err)
	must(t, os.WriteFile(path, []byte(text), 0o644))
	must(t, os.Chtimes(path, before.ModTime(), before.ModTime()))
	after, err := os.Stat(path)
	must(t, err)
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) ||
		after.Sys().(*syscall.Win32FileAttributeData).CreationTime != before.Sys().(*syscall.Win32FileAttributeData).CreationTime {
		t.Fatal("rewrite changed size, last-write time or creation time")
	}
}

func writeStatIdentitySource(root, rel, text string) error {
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return writeFile(p, text)
}
