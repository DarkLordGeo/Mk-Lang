// Why: a Dep that names an os or an arch joins the build of a covered
// target only, while the resolution and pkg.sum stay the same on every
// target; these tests pin the decoding and the narrowing.
//
// What: TestSelectArch_DepFields and TestTargetDeps.
//
// How: a package with path dependencies is resolved by a real check, then
// targetDeps narrows the resolved graph for each target and the kept
// packages and local names are compared.

package driver

import (
	"slices"
	"sort"
	"testing"

	"mk/internal/types"
)

// TestSelectArch_DepFields: a Dep's os and arch decode, and a Dep that
// leaves them out reads them as "" (every target).
func TestSelectArch_DepFields(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"pkg.mk": manifest(map[string]string{"deps": `[pkg.Dep(name: "u", path: "u", os: "linux", arch: "aarch64"), ` +
			`pkg.Dep(name: "v", path: "v")]`}),
		"src/main.mk": "import u\nimport v\n\nexport F(): int {\n    return u.U() + v.V()\n}\n",
		"u/pkg.mk":    "const Package = pkg.Package(\n    name: \"u\",\n)\n",
		"u/u.mk":      "export U(): int {\n    return 1\n}\n",
		"v/pkg.mk":    "const Package = pkg.Package(\n    name: \"v\",\n)\n",
		"v/v.mk":      "export V(): int {\n    return 2\n}\n",
	}
	s, err := NewSession(Config{Root: writeTree(t, files), Target: types.Aarch64Linux, LazyStd: true})
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	if m := s.pkgMan; m == nil || len(m.Deps) != 2 || m.Deps[0].OS != "linux" || m.Deps[0].Arch != "aarch64" ||
		m.Deps[1].OS != "" || m.Deps[1].Arch != "" {
		t.Errorf("deps %+v", s.pkgMan)
	}
}

// depGraphPkg: the root names a (aarch64 only) and b; b names a (every
// target) and w (windows only), in test_deps.
func depGraphPkg() map[string]string {
	return map[string]string{
		"app/pkg.mk": manifest(map[string]string{"name": `"app"`,
			"deps": `[pkg.Dep(name: "a", path: "../a", arch: "aarch64"), pkg.Dep(name: "b", path: "../b")]`}),
		"app/src/main.mk": "import b\n\nexport F(): int {\n    return b.B()\n}\n",
		"a/pkg.mk":        "const Package = pkg.Package(\n    name: \"a\",\n)\n",
		"a/a.mk":          "export A(): int {\n    return 1\n}\n",
		"b/pkg.mk": "const Package = pkg.Package(\n    name: \"b\",\n    deps: [pkg.Dep(name: \"a\", path: \"../a\")],\n" +
			"    test_deps: [pkg.Dep(name: \"w\", path: \"../w\", os: \"windows\")],\n)\n",
		"b/b.mk":   "import a\n\nexport B(): int {\n    return a.A() + 1\n}\n",
		"w/pkg.mk": "const Package = pkg.Package(\n    name: \"w\",\n)\n",
		"w/w.mk":   "export W(): int {\n    return 3\n}\n",
	}
}

func TestTargetDeps(t *testing.T) {
	t.Parallel()
	root := writeTree(t, depGraphPkg())
	for _, c := range []struct {
		target          types.Target
		kept, rootNames []string // kept by manifest name, in build order
		bNames          []string // b's local names
	}{
		{types.X86_64Linux, []string{"a", "b"}, []string{"b"}, []string{"a"}},
		{types.Aarch64Linux, []string{"a", "b"}, []string{"a", "b"}, []string{"a"}},
		{types.X86_64Windows, []string{"a", "w", "b"}, []string{"b"}, []string{"a", "w"}},
		{types.X86_64Macos, []string{"a", "b"}, []string{"b"}, []string{"a"}},
	} {
		s, err := NewSession(Config{Root: root + "/app", Target: c.target, LazyStd: true})
		if err != nil {
			t.Fatal(err)
		}
		clean(t, s.Check())
		order, local := targetDeps(c.target, s.walked, s.walkedRoot, s.walkedSelf)
		var kept []string
		for _, dp := range order {
			kept = append(kept, dp.man.Name)
		}
		if !slices.Equal(kept, c.kept) {
			t.Errorf("%s: kept %q, want %q", c.target.Name, kept, c.kept)
		}
		if got := mapKeys(local); !slices.Equal(got, c.rootNames) {
			t.Errorf("%s: root names %q, want %q", c.target.Name, got, c.rootNames)
		}
		for _, dp := range order {
			if dp.man.Name == "b" {
				if got := mapKeys(dp.local); !slices.Equal(got, c.bNames) {
					t.Errorf("%s: b's names %q, want %q", c.target.Name, got, c.bNames)
				}
			}
		}
		// The resolution is the same on every target: every package stays
		// walked, whatever the build keeps.
		if len(s.walked) != 3 {
			t.Errorf("%s: %d packages walked, want 3", c.target.Name, len(s.walked))
		}
	}
}

// mapKeys is the sorted keys of a local-name map.
func mapKeys(m map[string]*depPkg) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
