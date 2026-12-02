// Why: a universal dylib may hold two slices for one CPU (arm64e beside
// arm64, x86_64h beside x86_64), and ld64.lld reads the one whose subtype
// is the -arch's; the driver must read the same slice, or the names it
// places and the install name it checks are another file's.
//
// What: TestReadDylibSubtype (readMachoLib's slice of a universal dylib by
// CPU and subtype, and a dynamic link whose file holds only an arm64e
// slice failing mk check).
//
// How: thin dylibs are cross-linked from C and joined behind a fat header
// written by universalFile, with each slice's subtype stated.

package driver

import (
	"debug/macho"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// TestReadDylibSubtype: of a universal dylib, arm64 reads the slice whose
// subtype is arm64's (0, capability bits aside), not an arm64e one before
// or after it, and x86_64 the one whose subtype is x86_64's (3), not
// x86_64h's; a file whose only slice for the CPU has the other subtype is
// an error naming the slices it holds, and as a dynamic link's file E0202
// at its path.
func TestReadDylibSubtype(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	dir := t.TempDir()
	dylib := func(name string, tg types.Target, fn string) []byte {
		p := filepath.Join(dir, name, "libmks.dylib")
		machoDylib(t, tools, p, tg, "/usr/lib/libmks.dylib", "int "+fn+"(void) { return 1; }\n")
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	armE, arm, x86H, x86 := dylib("e", types.Aarch64Macos, "MkE"), dylib("a", types.Aarch64Macos, "MkA"), dylib("h", types.X86_64Macos, "MkH"), dylib("x", types.X86_64Macos, "MkX")
	a64, amd := uint32(macho.CpuArm64), uint32(macho.CpuAmd64)
	both := universalFile(false, fatSlice{a64, 2, armE}, fatSlice{a64, 0, arm}, fatSlice{amd, 8, x86H}, fatSlice{amd, 3, x86})
	for _, tc := range []struct {
		name string
		raw  []byte
		arch string
		want string
	}{
		{"arm64 after arm64e", both, "arm64", "MkA"},
		{"arm64 before arm64e", universalFile(false, fatSlice{a64, 0, arm}, fatSlice{a64, 2, armE}), "arm64", "MkA"},
		{"x86_64 before x86_64h", universalFile(false, fatSlice{amd, 3, x86}, fatSlice{amd, 8, x86H}), "x86_64", "MkX"},
		{"x86_64 after x86_64h", both, "x86_64", "MkX"},
		{"arm64 with a capability bit", universalFile(false, fatSlice{a64, 0x80000000, arm}), "arm64", "MkA"},
	} {
		got, err := readMachoLib(tc.raw, ".dylib", tc.arch)
		if err != nil || !slices.Equal(sortedKeys(got.funcs), []string{tc.want}) {
			t.Errorf("%s: %v; want the slice exporting %s", tc.name, err, tc.want)
			continue
		}
	}
	armEOnly := universalFile(false, fatSlice{a64, 2, armE}, fatSlice{amd, 3, x86})
	for _, tc := range []struct {
		name string
		raw  []byte
		arch string
		want string
	}{
		{"arm64e only", armEOnly, "arm64", "holds arm64e, x86_64, not arm64"},
		{"x86_64h only", universalFile(false, fatSlice{amd, 8, x86H}, fatSlice{a64, 0, arm}), "x86_64", "holds x86_64h, arm64, not x86_64"},
	} {
		if _, err := readMachoLib(tc.raw, ".dylib", tc.arch); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want one holding %q", tc.name, err, tc.want)
		}
	}
	r := check(t, Config{Root: writeTree(t, map[string]string{
		"pkg.mk":           ffiManifest([]string{linkLit("libmks.dylib", "dynamic", "lib/libmks.dylib", "aarch64-macos")}),
		"lib/libmks.dylib": string(armEOnly),
		"app/main.mk":      "export Main(sys: &System) {\n}\n",
	}), StdDir: fakeStd(t)})
	if got := lines(r); len(got) != 1 || !strings.HasSuffix(got[0], ":E0202") || fact(r.Report.Diags[0].Diag, "manifest") != "links[0].path" {
		t.Errorf("want one E0202 at links[0].path, got %q\n%s", got, r.Report.Text(r.Sources))
	}
}
