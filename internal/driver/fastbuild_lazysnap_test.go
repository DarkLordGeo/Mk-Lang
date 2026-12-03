// Why: the whole-build fast-path snapshot must compare the disk with the hash
// the front end saw, whether the front end read the source or used the cache.
// A rewrite between check and snapshot cannot be the input of an executable
// built from the old text.
//
// What: TestFastSnapshot_StatHitSourceRewrittenAfterCheck.
//
// How: builds a back-dated two-module package twice with the front end
// released as mk build does (records, stat manifests and stat hints in
// place), edits the root module, then drives one build's steps up to the
// snapshot by hand: Check (lib.mk stays unread on a stat hit and is read on
// Windows), rewrite lib.mk, start the snapshot and wait for it. A changed text
// leaves the snapshot unusable. An unchanged file or one with only encoding
// changes does not.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestFastSnapshot_StatHitSourceRewrittenAfterCheck(t *testing.T) {
	skipUnderCacheVerify(t)
	tools := needTools(t)

	type rewrite struct {
		name   string
		apply  func(t *testing.T, path string, crlf, bom bool, old time.Time) // nil: lib.mk untouched
		wantOK bool
	}
	libText := incPkg("x + 1")["lib/lib.mk"]
	writeLib := func(t *testing.T, path, text string, crlf, bom bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(encodeSource(text, crlf, bom)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rewrites := []rewrite{
		{name: "unchanged", wantOK: true},
		{name: "edited", apply: func(t *testing.T, p string, crlf, bom bool, _ time.Time) {
			writeLib(t, p, strings.Replace(libText, "x + 1", "x + 100", 1), crlf, bom)
		}},
		// Same size, mtime put back: the snapshot must still reject the edit.
		{name: "edited_stat_restored", apply: func(t *testing.T, p string, crlf, bom bool, old time.Time) {
			writeLib(t, p, strings.Replace(libText, "x + 1", "x + 2", 1), crlf, bom)
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}},
		// Only the encoding changes: the text compiled is still the text.
		{name: "reencoded", wantOK: true, apply: func(t *testing.T, p string, crlf, bom bool, _ time.Time) {
			writeLib(t, p, libText, !crlf, !bom)
		}},
	}
	encs := []struct {
		name      string
		crlf, bom bool
	}{{"lf", false, false}, {"crlf_bom", true, true}}

	for _, enc := range encs {
		for _, rw := range rewrites {
			t.Run(enc.name+"/"+rw.name, func(t *testing.T) {
				files := incPkg("x + 1")
				files["lib/lib.mk"] = encodeSource(files["lib/lib.mk"], enc.crlf, enc.bom)
				dir := writeTree(t, files)
				old := time.Now().Add(-time.Hour).Truncate(time.Second)
				for p := range files {
					if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(p)), old, old); err != nil {
						t.Fatal(err)
					}
				}
				out := filepath.Join(t.TempDir(), "app"+exeSuffix(HostTarget()))
				cfg := Config{Root: dir, Target: HostTarget(), Tools: tools, CacheDir: filepath.Join(t.TempDir(), "cache"),
					Timings: &bytes.Buffer{}, ReleaseFront: true, LazyStd: true}
				build := func() bool {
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
					return len(r.Timings) == 1 && r.Timings[0].Stage == "cache"
				}
				build()
				if !build() {
					t.Fatal("warm build of an unchanged tree missed the fast path")
				}
				appPath := filepath.Join(dir, "app", "app.mk")
				if err := os.WriteFile(appPath, []byte(strings.Replace(files["app/app.mk"], "lib.G(1)", "lib.G(2)", 1)), 0o644); err != nil {
					t.Fatal(err)
				}

				s, err := NewSession(cfg)
				if err != nil {
					t.Fatal(err)
				}
				s.forBuild = true
				if r := s.runCheck(); len(r.Report.Diags) > 0 {
					t.Fatalf("check failed: %s", r.Report.Text(r.Sources))
				}
				bins, err := s.bins()
				if err != nil {
					t.Fatal(err)
				}
				libPath := filepath.Join(dir, "lib", "lib.mk")
				var lib *fileNode
				for _, m := range s.pkgB.mods {
					for _, f := range m.files {
						if m.tree != nil && filepath.Join(m.tree.osRoot, filepath.FromSlash(f.rel)) == libPath {
							lib = f
						}
					}
				}
				if lib == nil || lib.src == nil {
					t.Fatal("lib.mk is not a file of the build")
				}
				wantHit := runtime.GOOS != "windows"
				if wantLoaded := !wantHit; lib.statHit != wantHit || lib.src.Loaded() != wantLoaded {
					t.Fatalf("lib.mk: statHit=%v loaded=%v, want statHit=%v loaded=%v", lib.statHit, lib.src.Loaded(), wantHit, wantLoaded)
				}

				if rw.apply != nil {
					rw.apply(t, libPath, enc.crlf, enc.bom, old)
				}
				done := s.startFastSnapshot(bins)
				snap := s.fastSnap
				done()
				if snap == nil {
					t.Fatal("no fast-build snapshot started")
				}
				if snap.ok != rw.wantOK {
					t.Fatalf("snapshot usable = %v, want %v", snap.ok, rw.wantOK)
				}
			})
		}
	}
}
