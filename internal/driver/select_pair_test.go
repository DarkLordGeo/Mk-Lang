// Why: one OS can need a different module per architecture (cpu/x86 on
// x86_64-linux, cpu/arm on aarch64-linux), so two selections for one OS
// with different architectures are one valid manifest, while two
// selections that both cover a target stay an error.
//
// What: TestSelectPair_SameOSArches, TestSelectPair_CacheFollowsArch,
// TestSelectPair_Overlap and TestSelectPair_LackingNamesTarget.
//
// How: temporary packages checked for each linux target (checking for
// another target needs no tool of that target). A selection is keyed by
// its (os, arch) pair, "" meaning every architecture; the overlap cases
// expect exactly one E0202 invalid at the later selection.

package driver

import (
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// pairSel is a targets field selecting cpu.native from cpu/x86 on
// x86_64-linux, cpu/arm on aarch64-linux and cpu/win on windows.
const pairSel = `[pkg.Select(os: "linux", arch: "x86_64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/x86")]), ` +
	`pkg.Select(os: "linux", arch: "aarch64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/arm")]), ` +
	`pkg.Select(os: "windows", modules: [pkg.Module(name: "cpu.native", dir: "cpu/win")])]`

func TestSelectPair_SameOSArches(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"pkg.mk":       manifest(map[string]string{"targets": pairSel}),
		"src/main.mk":  "import cpu.native\n\nexport F(): int {\n    return native.N()\n}\n",
		"cpu/x86/n.mk": "export N(): int {\n    return 1\n}\n",
		"cpu/arm/n.mk": "export N(): int {\n    return 2\n}\n",
		"cpu/win/n.mk": "export N(): int {\n    return 3\n}\n",
	})
	all := []string{"cpu/x86/n.mk", "cpu/arm/n.mk", "cpu/win/n.mk"}
	for _, c := range []struct {
		target types.Target
		file   string
	}{
		{types.X86_64Linux, "cpu/x86/n.mk"},
		{types.Aarch64Linux, "cpu/arm/n.mk"},
		{types.X86_64Windows, "cpu/win/n.mk"},
	} {
		r := check(t, Config{Root: dir, Target: c.target, CacheDir: t.TempDir()})
		clean(t, r)
		if !slices.Contains(r.Trace.ModulesResolved, "cpu.native") {
			t.Errorf("%s: ModulesResolved %q, want cpu.native", c.target.Name, r.Trace.ModulesResolved)
		}
		for _, f := range all {
			if got := parsedFile(r, f); got != (f == c.file) {
				t.Errorf("%s: parsed %s %v; FilesParsed %q", c.target.Name, f, got, r.Trace.FilesParsed)
			}
		}
	}
}

// TestSelectPair_CacheFollowsArch: one cache directory, the two linux
// targets cold then warm. Each selected directory holds a type error at a
// different line, so each target reports its own directory's error and no
// cached result stands in for the other target's.
func TestSelectPair_CacheFollowsArch(t *testing.T) {
	t.Parallel()
	sel := `[pkg.Select(os: "linux", arch: "x86_64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/x86")]), ` +
		`pkg.Select(os: "linux", arch: "aarch64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/arm")])]`
	dir := writeTree(t, map[string]string{
		"pkg.mk":       manifest(map[string]string{"targets": sel}),
		"src/main.mk":  "export F(): int {\n    return 1\n}\n",
		"cpu/x86/t.mk": "export T(): bool {\n    return 1\n}\n",
		"cpu/arm/t.mk": "export U(): int {\n    return 0\n}\n\nexport T(): bool {\n    return 2\n}\n",
	})
	cache := t.TempDir()
	x86 := []string{"cpu/x86/t.mk:2:12:E0301"}
	arm := []string{"cpu/arm/t.mk:6:12:E0301"}
	for i, st := range []struct {
		target types.Target
		want   []string
	}{
		{types.X86_64Linux, x86},
		{types.Aarch64Linux, arm},
		{types.X86_64Linux, x86},
		{types.Aarch64Linux, arm},
	} {
		r := frontCheck(t, Config{Root: dir, CacheDir: cache, Target: st.target})
		if got := lines(r); !slices.Equal(got, st.want) {
			t.Errorf("step %d (%s): diagnostics %q, want %q\n%s", i, st.target.Name, got, st.want, r.Report.Text(r.Sources))
		}
	}
}

func TestSelectPair_Overlap(t *testing.T) {
	t.Parallel()
	selA := func(os, arch string) string {
		a := ""
		if arch != "" {
			a = `arch: "` + arch + `", `
		}
		return `pkg.Select(os: "` + os + `", ` + a + `modules: [pkg.Module(name: "cpu.native", dir: "cpu/a")])`
	}
	selB := func(os, arch string) string { return strings.ReplaceAll(selA(os, arch), "cpu/a", "cpu/b") }
	for _, c := range []struct {
		name, sels, field string
	}{
		{"pair twice", selA("linux", "x86_64") + ", " + selB("linux", "x86_64"), "targets[1].arch"},
		{"pair then os", selA("linux", "aarch64") + ", " + selB("linux", ""), "targets[1].arch"},
		{"os then pair", selA("linux", "") + ", " + selB("linux", "x86_64"), "targets[1].arch"},
		{"os twice", selA("linux", "") + ", " + selB("linux", ""), "targets[1].os"},
		{"third overlaps first", selA("linux", "x86_64") + ", " + selB("linux", "aarch64") + ", " +
			strings.ReplaceAll(selA("linux", "x86_64"), "cpu/a", "cpu/c"), "targets[2].arch"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"pkg.mk":      targetsManifest(c.sels),
				"src/main.mk": "export F(): int {\n    return 1\n}\n",
				"cpu/a/a.mk":  "export N(): int {\n    return 1\n}\n",
				"cpu/b/b.mk":  "export N(): int {\n    return 2\n}\n",
				"cpu/c/c.mk":  "export N(): int {\n    return 3\n}\n",
			}
			r := check(t, Config{StdDir: fakeStd(t), Root: writeTree(t, files), Target: types.X86_64Linux})
			d := only(t, r, "E0202")
			if fact(d, "reason") != "invalid" || fact(d, "manifest") != c.field {
				t.Errorf("reason %q manifest %q, want invalid %s\n%s", fact(d, "reason"), fact(d, "manifest"), c.field,
					r.Report.Text(r.Sources))
			}
		})
	}
}

// TestSelectPair_LackingNamesTarget: a name the x86_64-linux selection maps
// and the aarch64-linux one lacks is one E0202 naming both selections by
// their target, not "linux" twice.
func TestSelectPair_LackingNamesTarget(t *testing.T) {
	t.Parallel()
	sel := `[pkg.Select(os: "linux", arch: "x86_64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/x86"), ` +
		`pkg.Module(name: "cpu.extra", dir: "cpu/x86e")]), ` +
		`pkg.Select(os: "linux", arch: "aarch64", modules: [pkg.Module(name: "cpu.native", dir: "cpu/arm")])]`
	files := map[string]string{
		"pkg.mk":        manifest(map[string]string{"targets": sel}),
		"src/main.mk":   "export F(): int {\n    return 1\n}\n",
		"cpu/x86/n.mk":  "export N(): int {\n    return 1\n}\n",
		"cpu/x86e/e.mk": "export E(): int {\n    return 1\n}\n",
		"cpu/arm/n.mk":  "export N(): int {\n    return 2\n}\n",
	}
	r := check(t, Config{StdDir: fakeStd(t), Root: writeTree(t, files), Target: types.X86_64Linux})
	d := only(t, r, "E0202")
	if fact(d, "manifest") != "targets[0].modules[1]" ||
		!strings.Contains(d.Message, "selected for x86_64-linux but not for aarch64-linux") {
		t.Errorf("manifest %q message %q", fact(d, "manifest"), d.Message)
	}
}
