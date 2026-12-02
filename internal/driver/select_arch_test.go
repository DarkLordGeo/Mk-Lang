// Why: a pkg.Select or pkg.Dep that names an architecture must apply on
// that architecture's targets only, and a misspelled architecture must be
// rejected rather than silently select nothing.
//
// What: TestSelectArch_ByArch, TestSelectArch_Invalid and
// TestSelectArch_CacheFollowsArch.
//
// How: temporary packages checked for several targets (checking for another
// target needs no tool of that target); the cache test shares one cache
// directory across the targets, so a module cached for one target must not
// stand in for another target's selection.

package driver

import (
	"slices"
	"testing"

	"mk/internal/types"
)

// archSelPkg is a package whose cpu.native module is cpu/arm on
// aarch64-linux and cpu/win on every windows target.
func archSelPkg() map[string]string {
	sel := `[pkg.Select(os: "linux", arch: "aarch64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/arm")]), ` +
		`pkg.Select(os: "windows", modules: [pkg.Module(name: "cpu.native", dir: "cpu/win")])]`
	return map[string]string{
		"pkg.mk":          manifest(map[string]string{"targets": sel}),
		"src/main.mk":     "import cpu.native\n\nexport F(): int {\n    return native.N()\n}\n",
		"cpu/arm/n.mk":    "export N(): int {\n    return 2\n}\n",
		"cpu/win/n.mk":    "export N(): int {\n    return 1\n}\n",
		"cpu/win/only.mk": "export W(): int {\n    return 3\n}\n",
	}
}

func TestSelectArch_ByArch(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, archSelPkg())
	for _, c := range []struct {
		target types.Target
		file   string // the selected directory's file the check reads
	}{
		{types.Aarch64Linux, "cpu/arm/n.mk"},
		{types.X86_64Windows, "cpu/win/n.mk"},
	} {
		r := check(t, Config{Root: dir, Target: c.target, CacheDir: t.TempDir()}) // cold: the trace shows the modules formed
		clean(t, r)
		if !slices.Contains(r.Trace.ModulesResolved, "cpu.native") || !parsedFile(r, c.file) {
			t.Errorf("%s: ModulesResolved %q FilesParsed %q, want cpu.native from %s",
				c.target.Name, r.Trace.ModulesResolved, r.Trace.FilesParsed, c.file)
		}
	}
	// x86_64-linux: the linux selection names aarch64 only, so no selection
	// covers the target and the import finds no module.
	r := check(t, Config{Root: dir, Target: types.X86_64Linux, CacheDir: t.TempDir()})
	expectLines(t, r, "src/main.mk:1:8:E0202")
	if len(r.Report.Diags) == 1 {
		if got := fact(r.Report.Diags[0].Diag, "reason"); got != "not-found" {
			t.Errorf("reason %q, want not-found", got)
		}
	}
	if parsedFile(r, "cpu/arm/n.mk") || parsedFile(r, "cpu/win/n.mk") {
		t.Errorf("x86_64-linux read a selected directory: FilesParsed %q", r.Trace.FilesParsed)
	}
}

// parsedFile reports whether the check parsed a file whose path ends in rel.
func parsedFile(r Result, rel string) bool {
	for _, f := range r.Trace.FilesParsed {
		if len(f) >= len(rel) && f[len(f)-len(rel):] == rel {
			return true
		}
	}
	return false
}

func TestSelectArch_Invalid(t *testing.T) {
	t.Parallel()
	mod := `modules: [pkg.Module(name: "cpu.native", dir: "cpu/a")]`
	for _, c := range []struct {
		name  string
		over  map[string]string
		field string
	}{
		{"select arch unknown", map[string]string{"targets": `[pkg.Select(os: "linux", arch: "arm64", ` + mod + `)]`}, "targets[0].arch"},
		{"select names no target", map[string]string{"targets": `[pkg.Select(os: "windows", arch: "aarch64", ` + mod + `)]`}, "targets[0].arch"},
		{"select overlap", map[string]string{"targets": `[pkg.Select(os: "linux", ` + mod + `), ` +
			`pkg.Select(os: "linux", arch: "aarch64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/b")])]`}, "targets[1].arch"},
		{"dep arch unknown", map[string]string{"deps": `[pkg.Dep(name: "u", path: "u", arch: "i386")]`}, "deps[0].arch"},
		{"dep os unknown", map[string]string{"deps": `[pkg.Dep(name: "u", path: "u", os: "dos")]`}, "deps[0].os"},
		{"dep names no target", map[string]string{"test_deps": `[pkg.Dep(name: "u", path: "u", os: "windows", arch: "aarch64")]`}, "test_deps[0].arch"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			text := manifest(c.over)
			if v, ok := c.over["test_deps"]; ok {
				text = text[:len(text)-2] + "    test_deps: " + v + ",\n)\n"
			}
			files := map[string]string{
				"pkg.mk":      text,
				"src/main.mk": "export F(): int {\n    return 1\n}\n",
				"cpu/a/a.mk":  "export N(): int {\n    return 1\n}\n",
				"cpu/b/b.mk":  "export N(): int {\n    return 2\n}\n",
				"u/pkg.mk":    "const Package = pkg.Package(\n    name: \"u\",\n)\n",
				"u/u.mk":      "export U(): int {\n    return 1\n}\n",
			}
			r := check(t, Config{StdDir: fakeStd(t), Root: writeTree(t, files), Target: types.X86_64Windows})
			d := only(t, r, "E0202")
			if fact(d, "reason") != "invalid" || fact(d, "manifest") != c.field {
				t.Errorf("reason %q manifest %q, want invalid %s\n%s", fact(d, "reason"), fact(d, "manifest"), c.field,
					r.Report.Text(r.Sources))
			}
		})
	}
}

// TestSelectArch_CacheFollowsArch: one cache directory, the checks for
// x86_64-linux and aarch64-linux, then both again from the warm cache. The
// module only aarch64 selects holds a type error: it is reported on
// aarch64-linux alone, so neither target's cached result stands in for the
// other's. The module set is read on the cold checks only: a warm check may
// replay its result without forming modules.
func TestSelectArch_CacheFollowsArch(t *testing.T) {
	t.Parallel()
	sel := `[pkg.Select(os: "linux", arch: "aarch64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/arm")])]`
	dir := writeTree(t, map[string]string{
		"pkg.mk":       manifest(map[string]string{"targets": sel}),
		"src/main.mk":  "export F(): int {\n    return 1\n}\n",
		"cpu/arm/t.mk": "export T(): bool {\n    return 1\n}\n",
	})
	cache := t.TempDir()
	steps := []struct {
		target types.Target
		want   []string
	}{
		{types.X86_64Linux, nil},
		{types.Aarch64Linux, []string{"cpu/arm/t.mk:2:12:E0301"}},
		{types.X86_64Linux, nil},
		{types.Aarch64Linux, []string{"cpu/arm/t.mk:2:12:E0301"}},
	}
	for i, st := range steps {
		r := frontCheck(t, Config{Root: dir, CacheDir: cache, Target: st.target})
		if got := lines(r); !slices.Equal(got, st.want) {
			t.Errorf("step %d (%s): diagnostics %q, want %q\n%s", i, st.target.Name, got, st.want, r.Report.Text(r.Sources))
		}
		if got := slices.Contains(r.Trace.ModulesResolved, "cpu.native"); i < 2 && got != (st.target == types.Aarch64Linux) {
			t.Errorf("step %d (%s): cpu.native formed %v; ModulesResolved %q", i, st.target.Name, got, r.Trace.ModulesResolved)
		}
	}
}
