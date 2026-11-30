// Why: a directory must be one package however a Dep reaches it, a vendored
// copy must survive a move, and a package's own kit/ or collection/ folder
// must not collide with a dependency's files. PR 37's first version keyed a
// kit or collection package by how the Dep named it, and these cases broke.
//
// What: TestDirs_OwnKitAndCollectionFolders, TestDirs_InTreeCollection,
// TestDirs_OneDirectoryOnePackage, TestDirs_VendorSurvivesMove,
// TestDirs_FetchedPackageNamesNoCollection, TestDirs_InstallOrderAndNames,
// TestDirs_KitsDirectoryOneAnswer, TestDirs_SingleFileNoteOnlyWhenSiblingHelps.
//
// How: each test writes a small tree, checks it with the stand-in std, and
// compares the diagnostics, the build list (mk tree) or vendor/index.txt.
// Nothing reaches the network or the user's directories.

package driver

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// libsTree is a shared library directory in the usual layout: units depends
// on its sibling common by ../common.
func libsTree() map[string]string {
	return map[string]string{
		"libs/common/pkg.mk":    "const Package = pkg.Package(name: \"common\")\n",
		"libs/common/common.mk": "export struct Meters {\n    export v: i64\n}\n",
		"libs/units/pkg.mk": "const Package = pkg.Package(\n    name: \"units\",\n" +
			"    deps: [pkg.Dep(name: \"common\", path: \"../common\")],\n)\n",
		"libs/units/units.mk": "import common\n\nexport Km(n: i64): common.Meters {\n    return common.Meters(v: n * 1000)\n}\n",
	}
}

func TestDirs_OwnKitAndCollectionFolders(t *testing.T) {
	std := fakeStd(t)
	// A package with its own module kit.web, beside a dependency on the kit
	// web: the two used to share the SourceMap path kit/web/web.mk.
	ws := writeTree(t, map[string]string{
		"kits/web/pkg.mk":    "const Package = pkg.Package(name: \"web\")\n",
		"kits/web/web.mk":    "export Hello(): str {\n    return \"from kit\"\n}\n",
		"app/pkg.mk":         "const Package = pkg.Package(\n    name: \"app\",\n    deps: [pkg.Dep(name: \"web\", kit: \"web\")],\n)\n",
		"app/src/main.mk":    "import web\n\nexport Run(): str {\n    return web.Hello()\n}\n",
		"app/kit/web/web.mk": "export Local(): str {\n    return \"own module\"\n}\n",
	})
	clean(t, depCheck(t, filepath.Join(ws, "app"), Config{StdDir: std, KitsDir: filepath.Join(ws, "kits"), CacheDir: t.TempDir()}))

	// The same with a collection: collection/team/units is the package's own.
	ws = writeTree(t, map[string]string{
		"libs/units/pkg.mk":                  "const Package = pkg.Package(name: \"units\")\n",
		"libs/units/units.mk":                "export One(): int {\n    return 1\n}\n",
		"app/pkg.mk":                         "const Package = pkg.Package(\n    name: \"app\",\n    deps: [pkg.Dep(name: \"units\", collection: \"team\")],\n)\n",
		"app/src/main.mk":                    "import units\n\nexport Run(): int {\n    return units.One()\n}\n",
		"app/collection/team/units/units.mk": "export Own(): int {\n    return 2\n}\n",
	})
	clean(t, depCheck(t, filepath.Join(ws, "app"), Config{StdDir: std,
		Collections: map[string]string{"team": filepath.Join(ws, "libs")}, CacheDir: t.TempDir()}))
}

func TestDirs_InTreeCollection(t *testing.T) {
	// The collection's root is inside the package: its files are the
	// dependency's, and the module walk forms no module libs.units.
	ws := writeTree(t, map[string]string{
		"app/pkg.mk": "const Package = pkg.Package(\n    name: \"app\",\n" +
			"    collections: [pkg.Collection(name: \"team\", path: \"libs\")],\n" +
			"    deps: [pkg.Dep(name: \"units\", collection: \"team\")],\n)\n",
		"app/src/main.mk":         "import units\n\nexport Run(): int {\n    return units.One()\n}\n",
		"app/libs/units/pkg.mk":   "const Package = pkg.Package(name: \"units\")\n",
		"app/libs/units/units.mk": "export One(): int {\n    return 1\n}\n",
	})
	clean(t, depCheck(t, filepath.Join(ws, "app"), Config{CacheDir: t.TempDir()}))
	// The same through --collection, which no manifest sees.
	ws = writeTree(t, map[string]string{
		"app/pkg.mk":              "const Package = pkg.Package(\n    name: \"app\",\n    deps: [pkg.Dep(name: \"units\", collection: \"team\")],\n)\n",
		"app/src/main.mk":         "import units\n\nexport Run(): int {\n    return units.One()\n}\n",
		"app/libs/units/pkg.mk":   "const Package = pkg.Package(name: \"units\")\n",
		"app/libs/units/units.mk": "export One(): int {\n    return 1\n}\n",
	})
	clean(t, depCheck(t, filepath.Join(ws, "app"), Config{
		Collections: map[string]string{"team": filepath.Join(ws, "app", "libs")}, CacheDir: t.TempDir()}))
}

func TestDirs_OneDirectoryOnePackage(t *testing.T) {
	files := libsTree()
	files["app/pkg.mk"] = "const Package = pkg.Package(\n    name: \"app\",\n    deps: [\n" +
		"        pkg.Dep(name: \"units\", collection: \"team\"),\n        pkg.Dep(name: \"common\", collection: \"team\"),\n    ],\n)\n"
	files["app/src/main.mk"] = "import units\nimport common\n\nexport Run(): i64 {\n    m: common.Meters = units.Km(2)\n    return m.v\n}\n"
	ws := writeTree(t, files)
	app := filepath.Join(ws, "app")
	cfg := Config{StdDir: fakeStd(t), Collections: map[string]string{"team": filepath.Join(ws, "libs")}, CacheDir: t.TempDir()}
	clean(t, depCheck(t, app, cfg))
	tree, err := cmdSession(t, cfg, app).Tree()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range tree.Lines {
		if strings.Contains(l, "common") && !strings.Contains(l, "(above)") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("tree shows %d common packages, want one:\n%s", n, strings.Join(tree.Lines, "\n"))
	}

	// A kit reached as kit: and as a path into the kits directory is one.
	ws = writeTree(t, map[string]string{
		"kits/web/pkg.mk": "const Package = pkg.Package(name: \"web\")\n",
		"kits/web/web.mk": "export Hello(): str {\n    return \"hi\"\n}\n",
		"app/pkg.mk": "const Package = pkg.Package(\n    name: \"app\",\n    deps: [\n" +
			"        pkg.Dep(name: \"web\", kit: \"web\"),\n        pkg.Dep(name: \"web2\", path: \"../kits/web\"),\n" +
			"        pkg.Dep(name: \"web3\", collection: \"kits\", path: \"web\"),\n    ],\n)\n",
		"app/src/main.mk": "import web\nimport web2\n\nexport Run(): str {\n    return web.Hello() + web2.Hello()\n}\n",
	})
	app = filepath.Join(ws, "app")
	cfg = Config{StdDir: fakeStd(t), KitsDir: filepath.Join(ws, "kits"), CacheDir: t.TempDir()}
	tree, err = cmdSession(t, cfg, app).Tree()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range tree.Lines[1:] {
		if !strings.Contains(l, "(kit:web)") {
			t.Errorf("tree line %q: want every spelling to be kit:web\n%s", l, strings.Join(tree.Lines, "\n"))
		}
	}
}

func TestDirs_VendorSurvivesMove(t *testing.T) {
	files := libsTree()
	files["app/pkg.mk"] = "const Package = pkg.Package(\n    name: \"app\",\n    deps: [pkg.Dep(name: \"units\", collection: \"team\")],\n)\n"
	files["app/src/main.mk"] = "import units\n\nexport Run(): i64 {\n    m := units.Km(2)\n    return m.v\n}\n"
	ws := writeTree(t, files)
	app := filepath.Join(ws, "app")
	std := fakeStd(t)
	cfg := Config{StdDir: std, Collections: map[string]string{"team": filepath.Join(ws, "libs")}, CacheDir: t.TempDir()}
	clean(t, depCheck(t, app, cfg))
	vr, err := cmdSession(t, cfg, app).Vendor()
	if err != nil {
		t.Fatal(err)
	}
	clean(t, vr.Result)
	idx, _ := os.ReadFile(filepath.Join(app, "vendor", vendorIndexFile))
	for _, want := range []string{"team:common - common_", "team:units - units_"} {
		if !strings.Contains(string(idx), want) {
			t.Errorf("vendor/index.txt lacks %q:\n%s", want, idx)
		}
	}
	if strings.Contains(string(idx), "..") {
		t.Errorf("vendor/index.txt names a machine's directory:\n%s", idx)
	}

	// Moved to a directory with no libs beside it and no mapping.
	moved := filepath.Join(t.TempDir(), "moved")
	copyDirAll(t, app, moved)
	clean(t, depCheck(t, moved, Config{StdDir: std, Offline: true, Locked: true, CacheDir: t.TempDir()}))

	// team mapped to another copy of the libraries: vendor/ still decides,
	// with no "has no line" note.
	other := filepath.Join(t.TempDir(), "libs2")
	copyDirAll(t, filepath.Join(ws, "libs"), other)
	r := depCheck(t, moved, Config{StdDir: std, Offline: true, Locked: true, CacheDir: t.TempDir(),
		Collections: map[string]string{"team": other}})
	clean(t, r)
	if strings.Contains(strings.Join(r.Notes, "\n"), "has no line") {
		t.Errorf("notes %q: a vendored build read around its index", r.Notes)
	}
}

func TestDirs_FetchedPackageNamesNoCollection(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	gs.tag("someone/colpkg", "1.0.0", map[string]string{
		"pkg.mk": "const Package = pkg.Package(\n    name: \"colpkg\",\n    deps: [pkg.Dep(name: \"u\", collection: \"team\")],\n)\n",
		"c.mk":   "export C(): int {\n    return 1\n}\n",
	})
	src := gs.source("someone/colpkg")
	ws := writeTree(t, map[string]string{
		"libs/u/pkg.mk": "const Package = pkg.Package(name: \"u\")\n",
		"libs/u/u.mk":   "export U(): int {\n    return 1\n}\n",
		"app/pkg.mk":    depManifest("app", srcDep("colpkg", src, "1.0.0")),
		"app/a.mk":      "export A(): int {\n    return 1\n}\n",
	})
	cfg := sourceCfg(gs, t.TempDir())
	cfg.Collections = map[string]string{"team": filepath.Join(ws, "libs")}
	r := depCheck(t, filepath.Join(ws, "app"), cfg)
	found := false
	for _, d := range r.Report.Diags {
		if fact(d.Diag, "reason") == "invalid" && strings.Contains(d.Diag.Message, "cannot name a collection dependency") {
			found = true
		}
	}
	if !found {
		t.Errorf("want E0202 invalid: a fetched package cannot name a collection dependency\n%s", r.Report.Text(r.Sources))
	}
}

func TestDirs_InstallOrderAndNames(t *testing.T) {
	std := fakeStd(t)
	kits := writeTree(t, map[string]string{
		"web/pkg.mk": "const Package = pkg.Package(name: \"web\")\n",
		"web/web.mk": "export Ok(): int {\n    return 1\n}\n",
	})
	// A web/ directory of the package does not hide the kit; ./web names it.
	app := writeTree(t, map[string]string{
		"pkg.mk":     depManifest("app"),
		"a.mk":       "export A(): int {\n    return 1\n}\n",
		"web/pkg.mk": "const Package = pkg.Package(name: \"web\")\n",
		"web/web.mk": "export Local(): int {\n    return 2\n}\n",
	})
	cfg := Config{StdDir: std, KitsDir: kits, Offline: true, CacheDir: t.TempDir()}
	res, err := cmdSession(t, cfg, app).Install("web", PkgOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Lines, "added web (kit:web)") {
		t.Errorf("install web = %q, want the kit", res.Lines)
	}
	man, _ := os.ReadFile(filepath.Join(app, "pkg.mk"))
	if !strings.Contains(string(man), `kit: "web"`) || strings.Contains(string(man), `path: "web"`) {
		t.Errorf("pkg.mk:\n%s", man)
	}
	// With no kit of that name the error says how to name the directory.
	app2 := writeTree(t, map[string]string{
		"pkg.mk":         depManifest("app"),
		"a.mk":           "export A(): int {\n    return 1\n}\n",
		"units/pkg.mk":   "const Package = pkg.Package(name: \"units\")\n",
		"units/units.mk": "export U(): int {\n    return 1\n}\n",
	})
	_, err = cmdSession(t, cfg, app2).Install("units", PkgOptions{})
	if err == nil || !strings.Contains(err.Error(), "./units") {
		t.Errorf("install units: %v, want the ./units hint", err)
	}
	if res, err = cmdSession(t, cfg, app2).Install("./units", PkgOptions{}); err != nil || !slices.Contains(res.Lines, "added units (units)") {
		t.Errorf("install ./units = %q, %v", res.Lines, err)
	}

	// A collection package is named by its manifest, as a local path is.
	col := writeTree(t, map[string]string{
		"u1/pkg.mk": "const Package = pkg.Package(name: \"units\")\n",
		"u1/u.mk":   "export U(): int {\n    return 1\n}\n",
	})
	app3 := writeTree(t, map[string]string{"pkg.mk": depManifest("app"), "a.mk": "export A(): int {\n    return 1\n}\n"})
	cfg.Collections = map[string]string{"team": col}
	if res, err = cmdSession(t, cfg, app3).Install("team:u1", PkgOptions{}); err != nil || !slices.Contains(res.Lines, "added units (team:u1)") {
		t.Errorf("install team:u1 = %q, %v", res.Lines, err)
	}
}

func TestDirs_KitsDirectoryOneAnswer(t *testing.T) {
	std := fakeStd(t)
	ws := writeTree(t, map[string]string{
		"mykits/web/pkg.mk": "const Package = pkg.Package(name: \"web\")\n",
		"mykits/web/web.mk": "export Ok(): int {\n    return 1\n}\n",
		"app/pkg.mk":        "const Package = pkg.Package(\n    name: \"app\",\n    collections: [pkg.Collection(name: \"kits\", path: \"../mykits\")],\n)\n",
		"app/a.mk":          "export A(): int {\n    return 1\n}\n",
	})
	app := filepath.Join(ws, "app")
	cfg := Config{Root: app, StdDir: std, Offline: true, CacheDir: t.TempDir()}
	kits, err := ListKits(cfg)
	if err != nil || len(kits) != 1 || kits[0].Name != "web" || !strings.Contains(kits[0].Path, "mykits") {
		t.Fatalf("ListKits = %+v, %v: want the manifest's kits collection", kits, err)
	}
	res, err := cmdSession(t, cfg, app).Install("web", PkgOptions{})
	if err != nil || !slices.Contains(res.Lines, "added web (kit:web)") {
		t.Errorf("install web = %q, %v: want the directory mk kits lists", res.Lines, err)
	}
	clean(t, res.Check)
}

func TestDirs_SingleFileNoteOnlyWhenSiblingHelps(t *testing.T) {
	std := fakeStd(t)
	// A plain typo beside an unrelated script: no advice that cannot work.
	dir := writeTree(t, map[string]string{
		"a.mk": "export Main(sys: &System) {\n    n := lenght(\"abc\")\n    _ = n\n}\n",
		"b.mk": "export Main(sys: &System) {\n}\n",
	})
	r := check(t, Config{Root: filepath.Join(dir, "a.mk"), StdDir: std, CacheDir: t.TempDir()})
	if len(r.Report.Diags) == 0 {
		t.Fatal("the typo checked clean")
	}
	if strings.Contains(strings.Join(r.Notes, "\n"), "single-file mode") {
		t.Errorf("a typo drew the single-file note: %q", r.Notes)
	}
	// A name a sibling declares does: and the advice is mk check .
	dir = writeTree(t, map[string]string{
		"main.mk":   "export Run(): int {\n    return Helper()\n}\n",
		"helper.mk": "Helper(): int {\n    return 7\n}\n",
	})
	r = check(t, Config{Root: filepath.Join(dir, "main.mk"), StdDir: std, CacheDir: t.TempDir()})
	notes := strings.Join(r.Notes, "\n")
	if !strings.Contains(notes, "mk check .") || strings.Contains(notes, "mk run") {
		t.Errorf("notes %q, want the mk check . advice", r.Notes)
	}
}
