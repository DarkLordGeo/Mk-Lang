// Why: navigation, rename and diagnostics must follow the compiler's dependency
// choice, and an index id joined into a file path must be valid.
// What: tests for vendor index lookup and its effects on rename and rechecks.
// How: builds temporary packages with indexed, legacy and live dependencies.

package lsp

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mk/internal/driver"
)

func TestLSPVendorIndexChecked(t *testing.T) {
	t.Parallel()
	sum := sha256.Sum256([]byte("../util"))
	good := "util_" + hex.EncodeToString(sum[:4])
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := "tree-sha256:" + hex.EncodeToString(make([]byte, 32))
	index := "../util - " + good + " " + h + "\n" +
		"../evil - .. " + h + "\n" +
		"../std - std " + h + "\n" +
		"../stale - stale_00000000 " + h + "\n"
	if err := os.WriteFile(filepath.Join(dir, "vendor", "index.txt"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, writeFile(filepath.Join(dir, "pkg.mk"), depsManifest("app", "")))
	got := newServer(nil, Options{}).vendorIndexOf(dir)
	cfg := driver.Config{Root: dir}
	id, err := got.Path(cfg, "../util")
	must(t, err)
	if !got.Present() || id != good {
		t.Errorf("index ../util = %q, want %q", id, good)
	}
	for _, rel := range []string{"../evil", "../std", "../stale"} {
		id, err := got.Path(cfg, rel)
		must(t, err)
		if id != "" {
			t.Errorf("index %s = %q, want no match", rel, id)
		}
	}
}

// A 1.3 source package's index line,
// `<source> v<version> <canonical id> tree-sha256:`, whose id hashes
// "<source>@v<major>", is read; and a source dependency's canonical id is
// the driver's.
func TestLSPVendorIndexSourceLine(t *testing.T) {
	t.Parallel()
	src := "example.com/someone/toml"
	sum := sha256.Sum256([]byte(src + "@v1"))
	good := "toml_" + hex.EncodeToString(sum[:4])
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := "tree-sha256:" + hex.EncodeToString(make([]byte, 32))
	if err := os.WriteFile(filepath.Join(dir, "vendor", "index.txt"), []byte(src+" v1.2.0 "+good+" "+h+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := newServer(nil, Options{}).vendorIndexOf(dir)
	if id := got.Source(src, "1.0.0"); id != good {
		t.Errorf("index %s@v1 = %q, want %q", src, id, good)
	}
	for _, v := range []string{"1.3.0", "2.0.0"} {
		if id := got.Source(src, v); id != "" {
			t.Errorf("index %s@%s = %q, want no match", src, v, id)
		}
	}
	if got := sourceCIDOf(src, "1.2.0"); got != good {
		t.Errorf("sourceCIDOf %q, want %q", got, good)
	}
}

func indexedID(name, key string) string {
	sum := sha256.Sum256([]byte(key))
	return name + "_" + hex.EncodeToString(sum[:4])
}

func vendorRow(key, version, id string) string {
	return key + " " + version + " " + id + " tree-sha256:" + strings.Repeat("0", 64) + "\n"
}

func writeVendorFixture(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		must(t, os.MkdirAll(filepath.Dir(full), 0o755))
		must(t, writeFile(full, body))
	}
}

const (
	vendorUtilText = "export Two(): int {\n    return 2\n}\n"
	vendorAppText  = "import u = util.src\n\nexport A(): int {\n    return u.Two()\n}\n"
)

func vendorPathFixture(t *testing.T, layout string, workspace bool) (dir, app string) {
	t.Helper()
	dir = t.TempDir()
	app, rel, key := "app", ".././util", "../util"
	files := map[string]string{
		"util/pkg.mk":   depsManifest("util", ""),
		"util/src/u.mk": vendorUtilText,
	}
	if workspace {
		app, rel = "group/app", "../.././util"
		files["group/pkg.mk"] = "const Package = pkg.Package(\n    name: \"group\",\n    members: [\"app\"],\n)\n"
	}
	files[app+"/pkg.mk"] = depsManifest("app", `pkg.Dep(name: "util", path: "`+rel+`")`)
	files[app+"/src/a.mk"] = vendorAppText
	toolRel := "../" + app
	files["tool/pkg.mk"] = depsManifest("tool", `pkg.Dep(name: "app", path: "`+toolRel+`")`)
	files["tool/src/t.mk"] = "import a = app.src\n\nexport T(): int {\n    return a.A()\n}\n"
	var id string
	switch layout {
	case "indexed":
		id = indexedID("util", key)
		files[app+"/vendor/index.txt"] = vendorRow(key, "-", id)
	case "stale":
		id = "util"
		files[app+"/vendor/index.txt"] = vendorRow("../other", "-", indexedID("other", "../other"))
	case "malformed":
		id = "util"
		files[app+"/vendor/index.txt"] = "not an index row\n"
	case "empty":
		files[app+"/vendor/index.txt"] = "\r\n"
		id = "util"
	case "legacy":
		id = "util"
	}
	if id != "" {
		files[app+"/vendor/"+id+"/pkg.mk"] = depsManifest("util", "")
		files[app+"/vendor/"+id+"/src/u.mk"] = vendorUtilText
	}
	writeVendorFixture(t, dir, files)
	return dir, app
}

func TestLSPVendorPathDependantsRecheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, layout string
		workspace    bool
		want         bool
	}{
		{name: "indexed", layout: "indexed"},
		{name: "closed-workspace-member", layout: "indexed", workspace: true},
		{name: "stale-legacy", layout: "stale", want: true},
		{name: "malformed", layout: "malformed", want: true},
		{name: "empty-index", layout: "empty"},
		{name: "missing-index", layout: "legacy"},
		{name: "unvendored", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, app := vendorPathFixture(t, tc.layout, tc.workspace)
			s := newServer(nil, Options{CacheDir: testCache})
			aDir := filepath.Join(dir, filepath.FromSlash(app))
			uKey := "pkg:" + filepath.Join(dir, "util")
			aKey := "pkg:" + aDir
			tDir := filepath.Join(dir, "tool")
			tool := filepath.Join(tDir, "src", "t.mk")
			s.docs.open(pathURI(tool), tool, 1, "")
			// Watching util on disk never queues the closed member or walks
			// through it to the open tool.
			if tc.workspace {
				s.checkDependants(uKey)
				if len(s.queue) != 0 {
					t.Fatalf("queued checks through a closed workspace member: %v", s.queue)
				}
			}
			aPath := filepath.Join(aDir, "src", "a.mk")
			s.docs.open(pathURI(aPath), aPath, 1, vendorAppText)
			// There is no check snapshot yet, and util is still closed.
			s.checkDependants(uKey)
			for _, key := range []string{aKey, "pkg:" + tDir} {
				if got := s.takePending(key); got != tc.want {
					t.Errorf("queued %s = %t, want %t", key, got, tc.want)
				}
			}
			if tc.layout == "indexed" || tc.layout == "stale" {
				r := s.rootFor(aKey)
				if got := s.checkRoot(r); len(got.byFile) != 0 {
					t.Fatalf("app check: %v", got.byFile)
				}
				// Until the next check, the open root still uses its
				// resolved directories even if the index has been deleted.
				must(t, os.Remove(filepath.Join(aDir, "vendor", "index.txt")))
				s.checkDependants(uKey)
				if got := s.takePending(aKey); got != tc.want {
					t.Errorf("queued checked app = %t, want %t", got, tc.want)
				}
			}
		})
	}
}

func TestLSPVendorPathRename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, layout string
		workspace    bool
	}{
		{name: "indexed", layout: "indexed"},
		{name: "closed-workspace-member", layout: "indexed", workspace: true},
		{name: "stale-legacy", layout: "stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, app := vendorPathFixture(t, tc.layout, tc.workspace)
			uURI := pathURI(filepath.Join(dir, "util", "src", "u.mk"))
			aURI := pathURI(filepath.Join(dir, filepath.FromSlash(app), "src", "a.mk"))
			c := start(t)
			c.init(true)
			c.open(uURI, vendorUtilText)
			c.diagnostics(uURI)
			rename := func(uri, text, sub string) message {
				t.Helper()
				line, col := lineOf(t, text, sub)
				p := at(uri, line, col)
				p["newName"] = "Three"
				return c.call("textDocument/rename", p)
			}
			if tc.layout == "indexed" {
				if m := rename(uURI, vendorUtilText, "Two"); m.Error != nil {
					t.Errorf("rename with indexed consumer closed: %v", m.Error)
				}
			}
			c.open(aURI, vendorAppText)
			if d := c.diagnostics(aURI); len(d.Diagnostics) != 0 {
				t.Fatalf("app does not check: %+v", d.Diagnostics)
			}
			var m message
			if tc.layout == "stale" {
				m = rename(aURI, vendorAppText, "Two")
			} else {
				m = rename(uURI, vendorUtilText, "Two")
			}
			if m.Error != nil {
				t.Errorf("rename with consumer open: %v", m.Error)
			} else {
				var edits workspaceEdit
				c.result(m, &edits)
				if got := len(edits.Changes[uURI]); got != 1 {
					t.Errorf("rename edits in original = %d, want 1", got)
				}
				want := 0
				if tc.layout == "stale" {
					want = 1
				}
				if got := len(edits.Changes[aURI]); got != want {
					t.Errorf("rename edits in consumer = %d, want %d", got, want)
				}
			}
			c.shutdown()
		})
	}
}

func TestLSPVendorIndexVersionedPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const src = "example.com/someone/toml"
	const rawURL = "https://reader:example@example.invalid/ini.tar.gz"
	utilKey := "../util"
	if foldKey("../UTIL") == utilKey {
		utilKey = "../UTIL" // Windows path keys fold but source and URL keys do not.
	}
	cases := []struct {
		name, pkg, key, version, id, dep string
	}{
		{"util", "util", utilKey, "-", indexedID("util", foldKey(utilKey)), `pkg.Dep(name: "util", path: ".././util")`},
		{"math", "maths", "../maths", "v2.1.0", indexedID("maths", "../maths"), `pkg.Dep(name: "math", path: "../maths")`},
		{"toml", "toml", src, "v1.2.0", indexedID("toml", src+"@v1"), `pkg.Dep(name: "toml", source: "` + src + `", version: "1.0.0")`},
		{"ini", "ini", "https://***@example.invalid/ini.tar.gz", "-", urlCIDOf(rawURL), `pkg.Dep(name: "ini", url: "` + rawURL + `", hash: "sha256:` + strings.Repeat("0", 64) + `")`},
	}
	files := map[string]string{"src/a.mk": "export A(): int {\n    return 1\n}\n"}
	var deps []string
	for _, tc := range cases {
		files["vendor/index.txt"] += vendorRow(tc.key, tc.version, tc.id)
		files["vendor/"+tc.id+"/pkg.mk"] = depsManifest(tc.pkg, "")
		files["vendor/"+tc.id+"/src/u.mk"] = vendorUtilText
		deps = append(deps, tc.dep)
	}
	files["pkg.mk"] = depsManifest("app", strings.Join(deps, ", "))
	writeVendorFixture(t, dir, files)
	sess, err := driver.NewSession(driver.Config{Root: dir, CacheDir: testCache, Offline: true})
	must(t, err)
	if res := sess.Check(); len(res.Report.Diags) != 0 {
		t.Fatalf("driver check: %s", res.Report.Text(res.Sources))
	}
	s := newServer(nil, Options{})
	got, resolved := s.vendorIndexOf(dir), sess.DepDirs()
	paths := s.manifestDeps(&root{dir: dir})
	for _, tc := range cases {
		want := filepath.Join(dir, "vendor", tc.id)
		if pathKey(resolved[tc.name]) != pathKey(want) {
			t.Fatalf("driver %s directory = %q, want %q", tc.name, resolved[tc.name], want)
		}
		var id string
		switch tc.name {
		case "toml":
			id = got.Source(src, "1.0.0")
		case "ini":
			id = got.URL(rawURL)
		default:
			id = s.vendorPathID(got, dir, paths[tc.name])
		}
		if id != tc.id {
			t.Errorf("editor %s index id = %q, driver resolved %q", tc.name, id, resolved[tc.name])
		}
	}
}

func TestLSPVendorIndexRefreshes(t *testing.T) {
	t.Parallel()
	dir, app := vendorPathFixture(t, "indexed", false)
	s := newServer(nil, Options{CacheDir: testCache})
	r := s.rootFor("pkg:" + filepath.Join(dir, "util"))
	index := filepath.Join(dir, app, "vendor", "index.txt")
	if got := s.dependants(r); len(got) != 0 {
		t.Errorf("dependants with initial index = %v, want none", got)
	}
	info, err := os.Stat(index)
	must(t, err)
	must(t, writeFile(index, vendorRow("../else", "-", indexedID("else", "../else"))))
	stamp := info.ModTime().Add(-time.Hour)
	must(t, os.Chtimes(index, stamp, stamp))
	if got := s.dependants(r); len(got) != 1 {
		t.Errorf("dependants after index rewrite = %v, want app", got)
	}
	must(t, writeFile(index, vendorRow("../util", "-", indexedID("util", "../util"))))
	if got := s.dependants(r); len(got) != 0 {
		t.Errorf("dependants after index restored = %v, want none", got)
	}
	must(t, os.Remove(index))
	if got := s.dependants(r); len(got) != 1 {
		t.Errorf("dependants after index removal = %v, want app", got)
	}
}

// assertPathDependant checks both rename's dependency discovery and, when
// the consumer is open, watched-file rechecks before its first check.
func assertPathDependant(t *testing.T, s *Server, app, util string, want bool) {
	t.Helper()
	u := s.rootFor("pkg:" + util)
	var expected []dependant
	if want {
		expected = []dependant{{dir: app, name: "util"}}
	}
	if got := s.dependants(u); !slices.Equal(got, expected) {
		t.Errorf("dependants = %v, want %v", got, expected)
	}
	uri := pathURI(filepath.Join(util, "src", "u.mk"))
	if _, got := s.pathDepRoot(&root{dir: app}, uri); got != want {
		t.Errorf("live dependency is a rename root = %t, want %t", got, want)
	}
	if s.isOpenRoot(app) {
		s.checkDependants(u.key)
		if got := s.takePending("pkg:" + app); got != want {
			t.Errorf("queued consumer check = %t, want %t", got, want)
		}
	}
}

func assertPathDependencyDir(t *testing.T, app, want string) {
	t.Helper()
	sess, err := driver.NewSession(driver.Config{Root: app, CacheDir: testCache, Offline: true})
	must(t, err)
	if res := sess.Check(); len(res.Report.Diags) != 0 {
		t.Fatalf("driver check: %s", res.Report.Text(res.Sources))
	}
	if got := sess.DepDirs()["util"]; pathKey(got) != pathKey(want) {
		t.Fatalf("driver resolved util to %q, want %q", got, want)
	}
}

func TestLSPVendorPath_CollectionAndKit(t *testing.T) {
	for _, tc := range []struct {
		name, key, collections string
		workspace, kits        bool
	}{
		{name: "collection", key: "team:util", collections: `pkg.Collection(name: "team", path: "../libs")`},
		{name: "workspace-collection", key: "team:util", collections: `pkg.Collection(name: "team", path: "../libs")`, workspace: true},
		{name: "kits-directory", key: "kit:util", kits: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("MK_COLLECTIONS", "")
			if tc.kits {
				t.Setenv("MK_KITS", filepath.Join(dir, "libs"))
			}
			app, rel := "app", "../libs/util"
			files := map[string]string{
				"libs/util/pkg.mk":   depsManifest("util", ""),
				"libs/util/src/u.mk": vendorUtilText,
			}
			collections := ""
			if tc.collections != "" {
				collections = "    collections: [" + tc.collections + "],\n"
			}
			if tc.workspace {
				app, rel = "group/app", "../../libs/util"
				files["group/pkg.mk"] = "const Package = pkg.Package(\n    name: \"group\",\n    members: [\"app\"],\n" + collections + ")\n"
				collections = ""
			}
			files[app+"/pkg.mk"] = "const Package = pkg.Package(\n    name: \"app\",\n" + collections +
				"    deps: [pkg.Dep(name: \"util\", path: \"" + rel + "\")],\n)\n"
			files[app+"/src/a.mk"] = vendorAppText
			writeLSPTree(t, dir, files)
			aDir := filepath.Join(dir, filepath.FromSlash(app))
			uDir := filepath.Join(dir, "libs", "util")
			// Session.Vendor is the operation run by mk vendor.
			sess, err := driver.NewSession(driver.Config{Root: aDir, CacheDir: testCache, Offline: true})
			must(t, err)
			result, err := sess.Vendor()
			must(t, err)
			if res := result.Result; len(res.Report.Diags) != 0 {
				t.Fatalf("vendor: %s", res.Report.Text(res.Sources))
			}
			id := indexedID("util", tc.key)
			index, err := os.ReadFile(filepath.Join(aDir, "vendor", "index.txt"))
			must(t, err)
			if !strings.HasPrefix(string(index), tc.key+" - "+id+" tree-sha256:") {
				t.Fatalf("vendor index = %q, want key %s and id %s", index, tc.key, id)
			}
			assertPathDependencyDir(t, aDir, filepath.Join(aDir, "vendor", id))

			s := newServer(nil, Options{CacheDir: testCache})
			s.folders = []string{dir}
			t.Run("closed", func(t *testing.T) { assertPathDependant(t, s, aDir, uDir, false) })
			aPath := filepath.Join(aDir, "src", "a.mk")
			s.docs.open(pathURI(aPath), aPath, 1, vendorAppText)
			t.Run("unchecked", func(t *testing.T) { assertPathDependant(t, s, aDir, uDir, false) })
		})
	}
}

func TestLSPVendorPath_WorkspaceMembershipEdits(t *testing.T) {
	t.Parallel()
	for _, firstMember := range []bool{true, false} {
		name := "add-member"
		if firstMember {
			name = "remove-member"
		}
		t.Run(name, func(t *testing.T) {
			dir, app := vendorPathFixture(t, "indexed", true)
			aDir := filepath.Join(dir, filepath.FromSlash(app))
			uDir := filepath.Join(dir, "util")
			manifest := filepath.Join(dir, "group", "pkg.mk")
			memberText, err := os.ReadFile(manifest)
			must(t, err)
			index := filepath.Join(aDir, "vendor", "index.txt")
			before, err := os.Stat(index)
			must(t, err)
			s := newServer(nil, Options{CacheDir: testCache})
			assertMembership := func(member bool) {
				t.Helper()
				text, depDir := depsManifest("group", ""), uDir
				if member {
					text, depDir = string(memberText), filepath.Join(aDir, "vendor", indexedID("util", "../util"))
				}
				must(t, writeFile(manifest, text))
				assertPathDependencyDir(t, aDir, depDir)
				assertPathDependant(t, s, aDir, uDir, !member)
			}
			assertMembership(firstMember)
			assertMembership(!firstMember)
			assertMembership(firstMember)
			after, err := os.Stat(index)
			must(t, err)
			if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				t.Fatal("the vendor index changed during workspace membership edits")
			}
		})
	}
}

func TestLSPVendorPath_NoncanonicalRows(t *testing.T) {
	t.Parallel()
	keys := []string{".././util", "../scratch/../util"}
	if filepath.Separator == '\\' {
		keys = append(keys, `..\util`)
	}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			dir, app := vendorPathFixture(t, "", false)
			aDir := filepath.Join(dir, app)
			uDir := filepath.Join(dir, "util")
			id := indexedID("util", key)
			writeLSPTree(t, aDir, map[string]string{
				"pkg.mk":                     depsManifest("app", `pkg.Dep(name: "util", path: "../util")`),
				"vendor/index.txt":           vendorRow(key, "-", id),
				"vendor/" + id + "/pkg.mk":   depsManifest("util", ""),
				"vendor/" + id + "/src/u.mk": vendorUtilText,
			})
			assertPathDependencyDir(t, aDir, uDir)
			s := newServer(nil, Options{CacheDir: testCache})
			assertPathDependant(t, s, aDir, uDir, true)
			aPath := filepath.Join(aDir, "src", "a.mk")
			s.docs.open(pathURI(aPath), aPath, 1, vendorAppText)
			assertPathDependant(t, s, aDir, uDir, true)
		})
	}
}
