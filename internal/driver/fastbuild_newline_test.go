// Why: the compiler reads every source through source.Normalize (a UTF-8
// byte-order mark dropped, "\r\n" turned into "\n"), so a file saved with
// Windows line endings or a BOM compiles to the same text as its LF twin; the
// whole-build fast path must hit on such files too, and still miss on a real
// edit.
//
// What: TestFastBuild_CRLFAndBOMSourcesHit.
//
// How: for each root kind (package, directory, single file), each file that
// can carry the encoding (module, root module, pkg.mk), and each backend and
// profile, writes the tree with CRLF and/or BOM bytes (one all-LF package as
// the control), builds it cold, builds
// it warm (a fast-path hit with the same bytes), edits it keeping the
// encoding (a miss), and builds it warm again (a hit with the new bytes).
// The back-dated cases build as mk build does with every mtime an hour old,
// so after the edit the untouched files reach the snapshot through their
// stat hints and must still let the warm build hit.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mk/internal/types"
)

// encodeSource returns text with its line ends as CRLF when crlf is set and
// a UTF-8 byte-order mark in front when bom is set.
func encodeSource(text string, crlf, bom bool) string {
	if crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	if bom {
		text = "\xef\xbb\xbf" + text
	}
	return text
}

func TestFastBuild_CRLFAndBOMSourcesHit(t *testing.T) {
	skipUnderCacheVerify(t)
	tools := needTools(t)
	cacheDir := filepath.Join(t.TempDir(), "cache")

	mainMk := "export Main(sys: &System): int {\n    return 3\n}\n"
	type tc struct {
		name    string
		files   map[string]string  // LF text, slash paths
		enc     map[string][2]bool // path -> {crlf, bom}
		root    string             // "" is the tree directory, else a file in it
		edit    string             // file to edit, keeping its encoding
		old     string
		new     string
		sameExe bool // the edit does not change the executable
		profile types.Profile
		backend BackendMode
		// backdate sets every file's mtime an hour back before the first
		// build and builds with the front end released, as mk build does:
		// after the edit the untouched files are stat-manifest hits whose
		// stat hints give the snapshot their hashes without a read.
		backdate bool
	}
	pkgCase := func(name string, enc map[string][2]bool, edit, old, new string, sameExe bool) tc {
		return tc{name: name, files: incPkg("x + 1"), enc: enc, edit: edit, old: old, new: new, sameExe: sameExe}
	}
	all := map[string][2]bool{"pkg.mk": {true, true}, "lib/lib.mk": {true, true}, "app/app.mk": {true, true}}
	cases := []tc{
		pkgCase("pkg/lf", nil, "lib/lib.mk", "x + 1", "x + 2", false),
		pkgCase("pkg/lib_crlf", map[string][2]bool{"lib/lib.mk": {true, false}}, "lib/lib.mk", "x + 1", "x + 2", false),
		pkgCase("pkg/lib_bom", map[string][2]bool{"lib/lib.mk": {false, true}}, "lib/lib.mk", "x + 1", "x + 2", false),
		pkgCase("pkg/lib_crlf_bom", map[string][2]bool{"lib/lib.mk": {true, true}}, "lib/lib.mk", "x + 1", "x + 2", false),
		pkgCase("pkg/app_crlf_bom", map[string][2]bool{"app/app.mk": {true, true}}, "app/app.mk", "lib.G(1)", "lib.G(2)", false),
		pkgCase("pkg/manifest_crlf", map[string][2]bool{"pkg.mk": {true, false}}, "pkg.mk", `name: "p"`, `name: "q"`, true),
		pkgCase("pkg/manifest_bom", map[string][2]bool{"pkg.mk": {false, true}}, "pkg.mk", `name: "p"`, `name: "q"`, true),
		pkgCase("pkg/all_crlf_bom", all, "lib/lib.mk", "x + 1", "x + 2", false),
		{name: "dir/crlf", files: map[string]string{"main.mk": mainMk}, enc: map[string][2]bool{"main.mk": {true, false}},
			edit: "main.mk", old: "return 3", new: "return 4"},
		{name: "dir/crlf_bom", files: map[string]string{"main.mk": mainMk}, enc: map[string][2]bool{"main.mk": {true, true}},
			edit: "main.mk", old: "return 3", new: "return 4"},
		{name: "file/crlf", files: map[string]string{"main.mk": mainMk}, enc: map[string][2]bool{"main.mk": {true, false}},
			root: "main.mk", edit: "main.mk", old: "return 3", new: "return 4"},
		{name: "file/bom", files: map[string]string{"main.mk": mainMk}, enc: map[string][2]bool{"main.mk": {false, true}},
			root: "main.mk", edit: "main.mk", old: "return 3", new: "return 4"},
	}
	for _, b := range []tc{
		pkgCase("backdated/lf", nil, "lib/lib.mk", "x + 1", "x + 2", false),
		pkgCase("backdated/all_crlf_bom_edit_lib", all, "lib/lib.mk", "x + 1", "x + 2", false),
		pkgCase("backdated/all_crlf_bom_edit_app", all, "app/app.mk", "lib.G(1)", "lib.G(2)", false),
		pkgCase("backdated/manifest_crlf_edit_lib", map[string][2]bool{"pkg.mk": {true, false}}, "lib/lib.mk", "x + 1", "x + 2", false),
	} {
		b.backdate = true
		cases = append(cases, b)
	}
	for _, v := range []struct {
		name    string
		profile types.Profile
		backend BackendMode
	}{{"release", types.Release, BackendLLVM}, {"native", types.Dev, BackendNative}} {
		c := pkgCase("pkg/all_crlf_bom_"+v.name, all, "lib/lib.mk", "x + 1", "x + 2", false)
		c.profile, c.backend = v.profile, v.backend
		cases = append(cases, c)
		f := tc{name: "file/crlf_bom_" + v.name, files: map[string]string{"main.mk": mainMk},
			enc: map[string][2]bool{"main.mk": {true, true}}, root: "main.mk", edit: "main.mk", old: "return 3", new: "return 4",
			profile: v.profile, backend: v.backend}
		cases = append(cases, f)
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for p, text := range c.files {
				e := c.enc[p]
				files[p] = encodeSource(text, e[0], e[1])
			}
			dir := writeTree(t, files)
			if c.backdate {
				old := time.Now().Add(-time.Hour)
				for p := range files {
					if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(p)), old, old); err != nil {
						t.Fatal(err)
					}
				}
			}
			root := dir
			if c.root != "" {
				root = filepath.Join(dir, c.root)
			}
			out := filepath.Join(t.TempDir(), "app"+exeSuffix(HostTarget()))
			cfg := Config{Root: root, Target: HostTarget(), Tools: tools, CacheDir: cacheDir, Timings: &bytes.Buffer{},
				Profile: c.profile, Backend: c.backend, ReleaseFront: c.backdate, LazyStd: c.backdate}
			build := func() (bool, []byte) {
				t.Helper()
				s, err := NewSession(cfg)
				if err != nil {
					t.Fatal(err)
				}
				r, paths, err := s.Build(out)
				if err != nil {
					t.Fatal(err)
				}
				if len(r.Report.Diags) > 0 || len(paths) != 1 {
					t.Fatalf("build failed: %d paths, diags=%s", len(paths), r.Report.Text(r.Sources))
				}
				b, err := os.ReadFile(paths[0])
				if err != nil {
					t.Fatal(err)
				}
				return len(r.Timings) == 1 && r.Timings[0].Stage == "cache", b
			}

			if hit, _ := build(); hit {
				t.Fatal("cold build hit the fast path")
			}
			hit, exe := build()
			if !hit {
				t.Fatal("warm build of an unchanged tree missed the fast path")
			}

			e := c.enc[c.edit]
			edited := strings.Replace(c.files[c.edit], c.old, c.new, 1)
			if edited == c.files[c.edit] {
				t.Fatalf("edit %q -> %q does not apply to %s", c.old, c.new, c.edit)
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(c.edit)), []byte(encodeSource(edited, e[0], e[1])), 0o644); err != nil {
				t.Fatal(err)
			}
			hit, editExe := build()
			if hit {
				t.Fatal("build after a real edit hit the fast path")
			}
			if !c.sameExe && bytes.Equal(editExe, exe) {
				t.Fatal("build after a real edit produced the pre-edit executable")
			}
			hit, warmExe := build()
			if !hit {
				t.Fatal("warm build after the edit missed the fast path")
			}
			if !bytes.Equal(warmExe, editExe) {
				t.Fatal("warm build after the edit returned other bytes than the edited build")
			}
		})
	}
}
