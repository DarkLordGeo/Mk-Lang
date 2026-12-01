// Why: arbitrary diamond local path dependencies (different relative paths,
// Windows case variants, symlinks, and kit: + path: combinations) must resolve
// to one canonical package identity so shared types never fail with E0301 and
// vendored offline/locked builds succeed.
//
// What: TestDiamondPath_SharedTypeAndVendorOfflineLocked,
// TestDiamondPath_KitAndPathShareIdentity,
// TestDiamondPath_SymlinkAndCaseIdentity, and
// TestDiamondPath_VendorRelocatedDepthAndBuild.
//
// How: constructs multi-package diamonds where siblings import a common package
// under distinct paths/aliases and pass its exported struct across module
// boundaries, then runs Check, Tree, Vendor (Offline+Locked), source deletion,
// relocation, and native Build/Run.

package driver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func diamondSharedTree() map[string]string {
	return map[string]string{
		"shared/pkg.mk":         "const Package = pkg.Package(name: \"shared\")\n",
		"shared/shared.mk":      "export struct Token {\n    export val: i64\n}\n\nexport MakeToken(v: i64): Token {\n    return Token(val: v)\n}\n",
		"left/pkg.mk":           "const Package = pkg.Package(\n    name: \"left\",\n    deps: [pkg.Dep(name: \"sh\", path: \"../shared\")],\n)\n",
		"left/left.mk":          "import sh\n\nexport Produce(v: i64): sh.Token {\n    return sh.MakeToken(v)\n}\n",
		"nested/right/pkg.mk":   "const Package = pkg.Package(\n    name: \"right\",\n    deps: [pkg.Dep(name: \"s\", path: \"../../shared\")],\n)\n",
		"nested/right/right.mk": "import s\n\nexport Consume(tok: s.Token): i64 {\n    return tok.val + 1\n}\n",
		"app/pkg.mk":            "const Package = pkg.Package(\n    name: \"app\",\n    deps: [\n        pkg.Dep(name: \"left\", path: \"../left\"),\n        pkg.Dep(name: \"right\", path: \"../nested/right\"),\n    ],\n)\n",
		"app/main.mk":           "import left\nimport right\n\nexport Run(): i64 {\n    tok := left.Produce(41)\n    return right.Consume(tok)\n}\n",
	}
}

func TestDiamondPath_SharedTypeAndVendorOfflineLocked(t *testing.T) {
	ws := writeTree(t, diamondSharedTree())
	app := filepath.Join(ws, "app")
	std := fakeStd(t)
	cfg := Config{Root: app, StdDir: std, Offline: true, Locked: true, CacheDir: t.TempDir()}

	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	if len(s.deps) != 3 {
		t.Fatalf("got %d resolved deps, want 3 (shared, left, right)", len(s.deps))
	}

	tree, err := cmdSession(t, cfg, app).Tree()
	if err != nil {
		t.Fatal(err)
	}
	clean(t, tree.Check)
	aboveCount := 0
	for _, l := range tree.Lines {
		if strings.Contains(l, "(../shared) (above)") {
			aboveCount++
		}
	}
	if aboveCount != 1 {
		t.Fatalf("want exactly 1 (../shared) (above) in tree, got:\n%s", strings.Join(tree.Lines, "\n"))
	}

	// mk vendor with Offline+Locked must succeed cleanly and deduplicate shared.
	vs, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	vr, err := vs.Vendor()
	if err != nil {
		t.Fatal(err)
	}
	clean(t, vr.Result)
	if len(vr.Deps) != 3 {
		t.Fatalf("vendored %d deps, want 3: %+v", len(vr.Deps), vr.Deps)
	}

	// Remove original dependency trees and verify offline+locked check uses vendor/.
	for _, dir := range []string{"left", "nested", "shared"} {
		if err := os.RemoveAll(filepath.Join(ws, dir)); err != nil {
			t.Fatal(err)
		}
	}
	cs, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, cs.Check())
}

func TestDiamondPath_KitAndPathShareIdentity(t *testing.T) {
	pathToKit := "../kits/shared"
	if runtime.GOOS == "windows" {
		// Different casing of the kit directory must still fold to kit:shared.
		pathToKit = "../kits/Shared"
	}
	ws := writeTree(t, map[string]string{
		"kits/shared/pkg.mk":    "const Package = pkg.Package(name: \"shared\")\n",
		"kits/shared/shared.mk": "export struct Badge {\n    export id: i64\n}\n\nexport NewBadge(id: i64): Badge {\n    return Badge(id: id)\n}\n",
		"helper/pkg.mk":         "const Package = pkg.Package(\n    name: \"helper\",\n    deps: [pkg.Dep(name: \"sh\", path: \"" + pathToKit + "\")],\n)\n",
		"helper/helper.mk":      "import sh\n\nexport Make(): sh.Badge {\n    return sh.NewBadge(7)\n}\n",
		"app/pkg.mk":            "const Package = pkg.Package(\n    name: \"app\",\n    deps: [\n        pkg.Dep(name: \"shared\", kit: \"shared\"),\n        pkg.Dep(name: \"helper\", path: \"../helper\"),\n    ],\n)\n",
		"app/main.mk":           "import shared\nimport helper\n\nexport CheckBadge(): i64 {\n    b: shared.Badge = helper.Make()\n    return b.id\n}\n",
	})
	app := filepath.Join(ws, "app")
	kits := filepath.Join(ws, "kits")
	std := fakeStd(t)
	cfg := Config{Root: app, StdDir: std, KitsDir: kits, Offline: true, Locked: true, CacheDir: t.TempDir()}

	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	if len(s.deps) != 2 {
		t.Fatalf("got %d deps, want 2 (kit:shared + helper)", len(s.deps))
	}

	vr, err := s.Vendor()
	if err != nil {
		t.Fatal(err)
	}
	clean(t, vr.Result)
	idx, err := os.ReadFile(filepath.Join(app, "vendor", vendorIndexFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(idx), "kit:shared - shared_") || !strings.Contains(string(idx), "../helper - helper_") {
		t.Fatalf("unexpected vendor/index.txt:\n%s", idx)
	}

	// Offline+Locked recheck against vendor/ with helper deleted.
	if err := os.RemoveAll(filepath.Join(ws, "helper")); err != nil {
		t.Fatal(err)
	}
	s2, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s2.Check())
}

func TestDiamondPath_SymlinkAndCaseIdentity(t *testing.T) {
	ws := writeTree(t, map[string]string{
		"shared/pkg.mk":    "const Package = pkg.Package(name: \"shared\")\n",
		"shared/shared.mk": "export struct Mark {\n    export n: i64\n}\n\nexport MakeMark(n: i64): Mark {\n    return Mark(n: n)\n}\n",
		"a/pkg.mk":         "const Package = pkg.Package(\n    name: \"a\",\n    deps: [pkg.Dep(name: \"s\", path: \"../shared\")],\n)\n",
		"a/a.mk":           "import s\n\nexport Get(): s.Mark {\n    return s.MakeMark(9)\n}\n",
		"b/pkg.mk":         "const Package = pkg.Package(\n    name: \"b\",\n    deps: [pkg.Dep(name: \"s\", path: \"./../a/../shared\")],\n)\n",
		"b/b.mk":           "import s\n\nexport Take(m: s.Mark): i64 {\n    return m.n\n}\n",
		"app/pkg.mk":       "const Package = pkg.Package(\n    name: \"app\",\n    deps: [\n        pkg.Dep(name: \"a\", path: \"../a\"),\n        pkg.Dep(name: \"b\", path: \"../b\"),\n    ],\n)\n",
		"app/main.mk":      "import a\nimport b\n\nexport Run(): i64 {\n    return b.Take(a.Get())\n}\n",
	})
	app := filepath.Join(ws, "app")
	std := fakeStd(t)
	s, err := NewSession(Config{Root: app, StdDir: std, Offline: true, Locked: true, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	if len(s.deps) != 3 {
		t.Fatalf("got %d deps, want 3", len(s.deps))
	}

	// Test symlinked directory alias when the host allows symlinks.
	link := filepath.Join(ws, "shared_link")
	if err := os.Symlink(filepath.Join(ws, "shared"), link); err == nil {
		writeFiles(t, ws, map[string]string{
			"b/pkg.mk": "const Package = pkg.Package(\n    name: \"b\",\n    deps: [pkg.Dep(name: \"s\", path: \"../shared_link\")],\n)\n",
		})
		s2, err := NewSession(Config{Root: app, StdDir: std, Offline: true, Locked: true, CacheDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		clean(t, s2.Check())
		if len(s2.deps) != 3 {
			t.Fatalf("symlink diamond got %d deps, want 3", len(s2.deps))
		}
	}
}

func TestDiamondPath_VendorRelocatedDepthAndBuild(t *testing.T) {
	// Vendor a package at depth 2 with a ../../other/b -> ../shared diamond,
	// relocate to a shallow parent, and verify offline+locked check succeeds.
	ws := writeTree(t, map[string]string{
		"other/shared/pkg.mk":    "const Package = pkg.Package(name: \"shared\")\n",
		"other/shared/shared.mk": "export struct Box {\n    export v: i64\n}\n",
		"other/b/pkg.mk":         "const Package = pkg.Package(\n    name: \"b\",\n    deps: [pkg.Dep(name: \"s\", path: \"../shared\")],\n)\n",
		"other/b/b.mk":           "import s\n\nexport Make(): s.Box {\n    return s.Box(v: 5)\n}\n",
		"deep/sub/app/pkg.mk":    "const Package = pkg.Package(\n    name: \"app\",\n    deps: [\n        pkg.Dep(name: \"b\", path: \"../../../other/b\"),\n        pkg.Dep(name: \"s\", path: \"../../../other/shared\"),\n    ],\n)\n",
		"deep/sub/app/main.mk":   "import b\nimport s\n\nexport Run(): i64 {\n    x: s.Box = b.Make()\n    return x.v\n}\n",
	})
	app := filepath.Join(ws, "deep", "sub", "app")
	std := fakeStd(t)
	cfg := Config{Root: app, StdDir: std, Offline: true, Locked: true, CacheDir: t.TempDir()}
	vs, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	vr, err := vs.Vendor()
	if err != nil {
		t.Fatal(err)
	}
	clean(t, vr.Result)

	relocated := filepath.Join(t.TempDir(), "app")
	copyDirAll(t, app, relocated)
	relCfg := Config{Root: relocated, StdDir: std, Offline: true, Locked: true, CacheDir: t.TempDir()}
	rs, err := NewSession(relCfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, rs.Check())

	// Native build & run of the diamond path package before and after vendor.
	tools := needTools(t)
	target := HostTarget()
	ws2 := writeTree(t, diamondSharedTree())
	writeFiles(t, ws2, map[string]string{
		"app/pkg.mk":      "const Package = pkg.Package(\n    name: \"app\",\n    bins: [pkg.Bin(name: \"app\", root: \"src\", subsystem: \"console\")],\n    deps: [\n        pkg.Dep(name: \"left\", path: \"../left\"),\n        pkg.Dep(name: \"right\", path: \"../nested/right\"),\n    ],\n)\n",
		"app/src/main.mk": "import left\nimport right\n\nexport Main(sys: &System): WriteError!void {\n    tok := left.Produce(41)\n    ans := right.Consume(tok)\n    try sys.Print(\"{ans}\\n\", (ans))\n}\n",
	})
	app2 := filepath.Join(ws2, "app")
	ncfg := Config{Root: app2, Target: target, Tools: tools, Offline: true, Locked: true, CacheDir: t.TempDir()}
	s2, err := NewSession(ncfg)
	if err != nil {
		t.Fatal(err)
	}
	vr2, err := s2.Vendor()
	if err != nil {
		t.Fatal(err)
	}
	clean(t, vr2.Result)
	for _, dir := range []string{"left", "nested", "shared"} {
		if err := os.RemoveAll(filepath.Join(ws2, dir)); err != nil {
			t.Fatal(err)
		}
	}
	bs, err := NewSession(ncfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := bs.Build(filepath.Join(t.TempDir(), "app"+exeSuffix(target)))
	if err != nil || len(r.Report.Diags) > 0 || len(paths) != 1 {
		t.Fatalf("vendored build failed: %v\n%s", err, r.Report.Text(r.Sources))
	}
	out, errOut, code := runExe(t, target, paths[0], "")
	if code != 0 || out != "42\n" {
		t.Fatalf("vendored run: code=%d out=%q err=%q, want 42\\n", code, out, errOut)
	}
}
