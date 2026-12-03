// Why: loading a manifest preserves source order in diagnostics even when
// the build uses a normalized, sorted view of the manifest.
// What: witnesses for manifest spans, hashes, directory lists and selectors.
// How: use the manifest step for decoded values and small tables for the
// path and target rules that operate on those values.

package driver

import (
	"slices"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

func TestManifest_BinSourceSpans(t *testing.T) {
	const text = `const App = pkg.Bin(name: "app", root: "src")

const Package = pkg.Package(
    name: "demo",
    bins: [(pkg.Bin(name: "zed", root: "./src")), App, pkg.Bin(name: "zed", root: "src/")],
)
`
	m, ds, sm := loadManifestText(t, text)
	if len(ds) != 0 {
		t.Fatalf("load manifest: %v: %s", diagCodes(ds), ds[0].Message)
	}
	wantBins := []Bin{{Name: "app", Root: "src"}, {Name: "zed", Root: "src"}, {Name: "zed", Root: "src"}}
	if !slices.Equal(m.Bins, wantBins) {
		t.Fatalf("bins = %v, want %v", m.Bins, wantBins)
	}
	for i, want := range []string{"bins[1]", "bins[0]", "bins[2]"} {
		if got := m.binField(i); got != want {
			t.Errorf("bin %d field = %q, want %q", i, got, want)
		}
	}
	for _, tc := range []struct{ field, want string }{
		{"bins[0].root", `"./src"`},
		{"bins[1].root", "App"},
		{"bins[2].root", `"src/"`},
		{"bins[2].cpu", `pkg.Bin(name: "zed", root: "src/")`},
		{"bins[2].root[0]", `"src/"`},
	} {
		if got := sm.Text(m.spanOf(tc.field)); got != tc.want {
			t.Errorf("%s span = %q, want %q", tc.field, got, tc.want)
		}
	}
	if got := m.spanOf("links[0].name"); got != m.Span {
		t.Errorf("omitted links span = %v, want package span %v", got, m.Span)
	}
	const zed = `pkg.Bin(name:"zed",root:"./src",link_script:"",cpu:"",subsystem:"",kind:"",abi:"",runtime:"")`
	const app = `pkg.Bin(name:"app",root:"src",link_script:"",cpu:"",subsystem:"",kind:"",abi:"",runtime:"")`
	const zedLast = `pkg.Bin(name:"zed",root:"src/",link_script:"",cpu:"",subsystem:"",kind:"",abi:"",runtime:"")`
	for _, tc := range []struct{ field, canon string }{
		{"bins", "[" + zed + "," + app + "," + zedLast + "]"},
		{"links", "[]"},
	} {
		if got, want := m.Fields[tc.field], source.HashString("mk.manifest.field.v1", tc.canon); got != want {
			t.Errorf("%s hash = %v, want %v", tc.field, got, want)
		}
	}
}

func TestManifest_DirectoryLayout(t *testing.T) {
	if got := (*Manifest)(nil).walkSkipped(); got != nil {
		t.Fatalf("nil manifest skips %v", got)
	}
	abs := t.TempDir()
	m := &Manifest{
		Bins:          []Bin{{Root: "."}, {Root: "./src//app/.."}},
		UnsafeModules: []string{"./src/unsafe/", "../outside", "/absolute"},
		Targets: []TargetSel{
			{OS: "windows", Modules: []ModuleSel{{Dir: "./os//windows/"}}},
			{OS: "linux", Arch: "aarch64", Modules: []ModuleSel{{Dir: "os/linux/arm/../aarch64"}}},
		},
		Deps: []Dep{
			{Path: "./local/pkg/.."}, {Path: "."}, {Path: ".."}, {Path: "../peer"}, {Path: abs},
			{Collection: "in", Name: "defaulted"}, {Collection: "in", Path: "other/../explicit"},
			{Collection: "out", Name: "external"}, {Collection: "abs", Name: "absolute"},
			{Collection: "undefined", Name: "unmapped"}, {Kit: "resolved"},
		},
		TestDeps: []Dep{{Path: "tests/only"}},
		Collections: []Collection{
			{Name: "in", Path: "vendorless/team"}, {Name: "out", Path: "../external"}, {Name: "abs", Path: abs},
		},
		extraSkip: []string{"kits/resolved"},
	}
	m.cleanDirs()
	if got := []string{m.Bins[0].Root, m.Bins[1].Root}; !slices.Equal(got, []string{"", "src"}) {
		t.Errorf("normalized bin roots = %v", got)
	}
	if !slices.Equal(m.UnsafeModules, []string{"src/unsafe", "../outside", "/absolute"}) {
		t.Errorf("normalized unsafe modules = %v", m.UnsafeModules)
	}
	want := []string{"os/windows", "os/linux/aarch64", "vendor", "local", "vendorless/team/defaulted", "vendorless/team/explicit", "kits/resolved"}
	if got := m.walkSkipped(); !slices.Equal(got, want) {
		t.Errorf("walk skipped = %q, want %q", got, want)
	}
}

func TestManifest_FieldOrder(t *testing.T) {
	want := []string{"name", "bins", "deps", "c_sources", "c_imports", "asm_sources", "targets", "unsafe_modules", "links"}
	got := ManifestFields()
	if !slices.Equal(got, want) {
		t.Fatalf("field order = %q, want %q", got, want)
	}
	got[0] = "changed"
	if again := ManifestFields(); !slices.Equal(again, want) {
		t.Errorf("field order after mutating a prior result = %q, want %q", again, want)
	}
}

func TestManifest_TargetSelectors(t *testing.T) {
	for _, tc := range []struct {
		label, os, arch string
		exact           []types.Target
	}{
		{label: ""},
		{label: "linux", os: "linux", exact: []types.Target{types.X86_64Linux, types.Aarch64Linux}},
		{label: "aarch64-linux", os: "linux", arch: "aarch64", exact: []types.Target{types.Aarch64Linux}},
		{label: "x86_64-windows", os: "windows", arch: "x86_64", exact: []types.Target{types.X86_64Windows}},
		{label: "aarch64-", arch: "aarch64", exact: []types.Target{types.Aarch64Linux, types.Aarch64Macos, types.Aarch64Nutshell}},
		{label: "macos", os: "macos", exact: []types.Target{types.X86_64Macos, types.Aarch64Macos}},
		{label: "freestanding", os: "freestanding", exact: []types.Target{types.X86_64Freestanding}},
		{label: "nutshell", os: "nutshell", exact: []types.Target{types.X86_64Nutshell, types.Aarch64Nutshell}},
	} {
		sel, dep := TargetSel{OS: tc.os, Arch: tc.arch}, Dep{OS: tc.os, Arch: tc.arch}
		if got := sel.label(); got != tc.label {
			t.Errorf("label = %q, want %q", got, tc.label)
		}
		for _, target := range types.AllTargets() {
			want := tc.exact == nil || slices.ContainsFunc(tc.exact, func(t types.Target) bool { return t.Name == target.Name })
			if sel.matches(target) != want || dep.covers(target) != want {
				t.Errorf("os %q arch %q target %s: selection %t, dependency %t, want %t",
					tc.os, tc.arch, target.Name, sel.matches(target), dep.covers(target), want)
			}
		}
	}
}
