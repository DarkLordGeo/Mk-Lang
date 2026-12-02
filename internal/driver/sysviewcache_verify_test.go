// Why: the extracted system view texts are code inside the mk binary, so
// two compilers must not share them, and MK_CACHE_VERIFY must catch a stale
// stored text as it catches every other stale entry.
// What: TestSysViewCache_KeyedByBuild, TestSysViewCache_Verify.
// How: checks one package against one cache under two build IDs; plants a
// stored extraction whose text differs from what this mk extracts and
// checks it under Config.CacheVerify.

package driver

import (
	"encoding/json"
	"strings"
	"testing"

	"mk/internal/cache"
	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// sysViewCheck checks the system view package at dir against cache under
// the build ID named build, and returns the result and the session's views.
func sysViewCheck(t *testing.T, dir, cache, std, build string, verify bool) (Result, *sysViews) {
	t.Helper()
	cfg := Config{Root: dir, Target: types.X86_64Windows, CacheDir: cache, StdDir: std,
		BuildID: source.HashString("test", build), CacheVerify: verify}
	cfg.TestHooks.SysViews = fakeSysViews(t)
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s.Check(), s.w.sysviews
}

// cacheVerifyFacts are the "where: what" of every E0000 of r.
func cacheVerifyFacts(r Result) []string {
	var out []string
	for _, d := range r.Report.Diags {
		if d.Diag.Code == diag.E0000 {
			out = append(out, fact(d.Diag, "where")+": "+fact(d.Diag, "what"))
		}
	}
	return out
}

// TestSysViewCache_KeyedByBuild: a check under another build ID misses
// the extraction a first compiler stored, and its key differs.
func TestSysViewCache_KeyedByBuild(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, sysPkg(sysPidMain, map[string]string{}))
	cache, std := t.TempDir(), sysViewTestStd(t, "")
	r, a := sysViewCheck(t, dir, cache, std, "a", false)
	clean(t, r)
	if a.hit {
		t.Fatal("a cold check hit")
	}
	if r, again := sysViewCheck(t, dir, cache, std, "a", false); !again.hit || again.key != a.key {
		clean(t, r)
		t.Fatal("a warm check of the same compiler missed")
	}
	r, b := sysViewCheck(t, dir, cache, std, "b", false)
	clean(t, r)
	if b.hit || b.key == a.key {
		t.Errorf("another compiler's check: hit %v, same key %v", b.hit, b.key == a.key)
	}
}

// TestSysViewCache_Verify: under MK_CACHE_VERIFY a warm, unchanged cache
// verifies with no diagnostic; a stored extraction whose text differs from
// the recomputed one is one E0000 where "cache verify" naming its key, the
// check goes on with the recomputed text, and the entry is replaced, so the
// next verify check is clean and a plain check hits the repaired entry.
func TestSysViewCache_Verify(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, sysPkg(sysPidMain, map[string]string{}))
	cacheDir, std := t.TempDir(), sysViewTestStd(t, "")
	r, cold := sysViewCheck(t, dir, cacheDir, std, "a", false)
	clean(t, r)
	r, warm := sysViewCheck(t, dir, cacheDir, std, "a", true)
	clean(t, r)
	if warm.key != cold.key {
		t.Fatal("a verify check computed another key")
	}
	st, err := cache.Open(cacheDir, cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	raw, ok, _ := st.Get(cache.KindCImport, cold.key)
	if !ok {
		t.Fatal("no stored extraction")
	}
	var out []extracted
	if err := json.Unmarshal(raw, &out); err != nil || len(out) == 0 {
		t.Fatalf("stored extraction: %v, %d modules", err, len(out))
	}
	wi := -1
	for i := range out {
		if out[i].Name == "windows" {
			wi = i
		}
	}
	if wi < 0 {
		t.Fatal("no windows module stored")
	}
	want := out[wi].Text
	out[wi].Text += "\n// a text this mk does not extract\n"
	planted, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveFile(cache.KindCImport, cold.key); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(cache.KindCImport, cold.key, planted); err != nil {
		t.Fatal(err)
	}
	stale, _ := sysViewCheck(t, dir, cacheDir, std, "a", true)
	e := cacheVerifyFacts(stale)
	if len(e) != 1 || !strings.Contains(e[0], "cache verify") || !strings.Contains(e[0], cold.key.String()) || len(stale.Report.Diags) != 1 {
		t.Fatalf("stale extraction: E0000s %q\n%s", e, stale.Report.Text(stale.Sources))
	}
	r, again := sysViewCheck(t, dir, cacheDir, std, "a", true)
	clean(t, r)
	r, plain := sysViewCheck(t, dir, cacheDir, std, "a", false)
	clean(t, r)
	if !plain.hit || again.key != cold.key {
		t.Errorf("after the repair: hit %v", plain.hit)
	}
	if got := sysText(plainSession(t, dir, cacheDir, std), "windows"); got != want {
		t.Errorf("the repaired entry's text:\n%s\nwant\n%s", got, want)
	}
}

// plainSession is a checked session of the system view package at dir
// under build "a", whose texts come from the cache.
func plainSession(t *testing.T, dir, cacheDir, std string) *Session {
	t.Helper()
	cfg := Config{Root: dir, Target: types.X86_64Windows, CacheDir: cacheDir, StdDir: std, BuildID: source.HashString("test", "a")}
	cfg.TestHooks.SysViews = fakeSysViews(t)
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	if !s.w.sysviews.hit {
		t.Fatal("the plain check missed")
	}
	return s
}
