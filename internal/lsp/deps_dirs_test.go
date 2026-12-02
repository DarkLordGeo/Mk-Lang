// Why: a kit or a collection package is the user's own editable code, and a
// package's own top-level kit/ or collection/ folder is its own module; the
// editor must open and diagnose the real files in both cases.
//
// What: TestLSPCollectionDefinitionOpensRealFile and
// TestLSPOwnKitFolderKeepsItsDiagnostics.
//
// How: packages written to a temporary workspace and checked through a
// scripted session: definition into a collection package must name the file
// in the collection's directory, not a read-only copy in the cache, and an
// error in app/kit/x.mk must be published for that file.

package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLSPTree(t *testing.T, ws string, files map[string]string) {
	t.Helper()
	for p, text := range files {
		full := filepath.Join(ws, filepath.FromSlash(p))
		must(t, os.MkdirAll(filepath.Dir(full), 0o755))
		must(t, writeFile(full, text))
	}
}

func TestLSPCollectionDefinitionOpensRealFile(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	const a = "import units\n\nexport A(): int {\n    return units.One()\n}\n"
	writeLSPTree(t, ws, map[string]string{
		"libs/units/pkg.mk":   depsManifest("units", ""),
		"libs/units/units.mk": "export One(): int {\n    return 1\n}\n",
		"app/pkg.mk": "const Package = pkg.Package(\n    name: \"app\",\n" +
			"    collections: [pkg.Collection(name: \"team\", path: \"../libs\")],\n" +
			"    deps: [pkg.Dep(name: \"units\", collection: \"team\")],\n)\n",
		"app/src/a.mk": a,
	})
	uri := pathURI(filepath.Join(ws, "app", "src", "a.mk"))
	c := start(t)
	c.init(true)
	c.open(uri, a)
	if p := c.diagnostics(uri); len(p.Diagnostics) != 0 {
		t.Fatalf("diagnostics: %+v", p.Diagnostics)
	}
	line, col := lineOf(t, a, "units.One()")
	var locs []Location
	c.result(c.call("textDocument/definition", at(uri, line, col+7)), &locs)
	if len(locs) != 1 {
		t.Fatalf("definition of units.One: %+v", locs)
	}
	got := filepath.ToSlash(mustPath(t, locs[0].URI))
	want := filepath.ToSlash(filepath.Join(ws, "libs", "units", "units.mk"))
	if !strings.EqualFold(got, want) {
		t.Errorf("definition opens %s, want the collection's own file %s", got, want)
	}
	c.shutdown()
}

func TestLSPOwnKitFolderKeepsItsDiagnostics(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	const bad = "export Bad(): int {\n    return nope\n}\n"
	writeLSPTree(t, ws, map[string]string{
		"app/pkg.mk":   "const Package = pkg.Package(name: \"app\")\n",
		"app/kit/x.mk": bad,
		"app/src/a.mk": "export A(): int {\n    return 1\n}\n",
	})
	uri := pathURI(filepath.Join(ws, "app", "kit", "x.mk"))
	c := start(t)
	c.init(true)
	c.open(uri, bad)
	p := c.diagnostics(uri)
	if len(p.Diagnostics) == 0 || !strings.Contains(p.Diagnostics[0].Message, "nope") {
		t.Errorf("diagnostics for app/kit/x.mk: %+v, want the unknown name on that file", p.Diagnostics)
	}
	c.shutdown()
}
