// Why: MK_CACHE_VERIFY recomputes every cache hit and reports a stored
// entry that differs, so a C import's stored bindings and a C object must be
// checked as every other entry is.
// What: TestCObjVerify_WarmClean, TestCObjVerify_StaleObject and
// TestCImportVerify_StaleBindings.
// How: a package with a C import (a static inline function, so a shim),
// a C source and a header is built warm under Config.CacheVerify; then a
// stored object's bytes, or a stored binding's text, are changed in place
// and the verify build must report the entry once.

package driver

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/cache"
	"mk/internal/source"
	"mk/internal/types"
)

// cobjVerifyFiles is a package whose C import needs a shim (k_inl) and
// whose C source includes the header.
func cobjVerifyFiles() map[string]string {
	return cBin("cv", "#define KVAL 7\nstatic inline int k_inl(int x) { return x * 2; }\nint k_fn(void);\n",
		"#include \"k.h\"\nint k_fn(void) { return KVAL; }\n",
		cMain("", "        a := k.k_inl(5)\n        b := k.k_fn()\n", "{a} {b}", "a: a, b: b"))
}

// buildRunCfg builds the package of cfg for the host, runs it, and returns
// the report and what it printed.
func buildRunCfg(t *testing.T, cfg Config) (Result, string) {
	t.Helper()
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(HostTarget())))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 {
		t.Fatalf("build: %d paths\n%s", len(paths), r.Report.Text(r.Sources))
	}
	out, errOut, code := runExe(t, HostTarget(), paths[0], "")
	if code != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	return r, out
}

// storedCObjs are the paths of the C object files in the store under dir.
func storedCObjs(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	root := filepath.Join(dir, "v1", string(cache.KindCObj))
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(p, ".sum") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// TestCObjVerify_WarmClean: a warm build of an unchanged package under
// MK_CACHE_VERIFY reports nothing: two compiles of the shim, a C source
// and its header give the same bytes, so verification has no false alarm,
// in the debug and the release profile.
func TestCObjVerify_WarmClean(t *testing.T) {
	tools := needTools(t)
	for _, release := range []bool{false, true} {
		dir := writeTree(t, cobjVerifyFiles())
		cfg := Config{Root: dir, Tools: tools, CacheDir: t.TempDir()}
		if release {
			cfg.Profile = types.Release
		}
		r, out := buildRunCfg(t, cfg)
		clean(t, r)
		if out != "10 7\n" {
			t.Fatalf("release %v: cold build printed %q", release, out)
		}
		cfg.CacheVerify = true
		r, out = buildRunCfg(t, cfg)
		if e := cacheVerifyFacts(r); len(e) > 0 || out != "10 7\n" {
			t.Errorf("release %v: verify over a warm cache: %q, printed %q\n%s", release, e, out, r.Report.Text(r.Sources))
		}
	}
}

// TestCObjVerify_StaleObject: each stored C object (the shim's and the C
// source's), its bytes changed in place with its length kept, so the store
// still serves it, is one E0000 where "cache verify" under MK_CACHE_VERIFY;
// the build links the recomputed object, and the entry is replaced, so the
// next verify build is clean and a plain build links the repaired object.
func TestCObjVerify_StaleObject(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, cobjVerifyFiles())
	cacheDir := t.TempDir()
	cfg := Config{Root: dir, Tools: tools, CacheDir: cacheDir}
	r, _ := buildRunCfg(t, cfg)
	clean(t, r)
	objs := storedCObjs(t, cacheDir)
	if len(objs) != 2 {
		t.Fatalf("stored C objects %q, want the shim's and k.c's", objs)
	}
	verify := cfg
	verify.CacheVerify = true
	for _, p := range objs {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		good := bytes.Clone(b)
		b[len(b)/2] ^= 0x5a
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		r, out := buildRunCfg(t, verify)
		e := cacheVerifyFacts(r)
		if len(e) != 1 || !strings.Contains(e[0], "cache verify") || !strings.Contains(e[0], string(cache.KindCObj)) || len(r.Report.Diags) != 1 || out != "10 7\n" {
			t.Fatalf("%s changed: E0000s %q, printed %q\n%s", filepath.Base(p), e, out, r.Report.Text(r.Sources))
		}
		r, out = buildRunCfg(t, verify)
		if e := cacheVerifyFacts(r); len(e) > 0 || out != "10 7\n" {
			t.Errorf("%s: the verify build after the repair: %q, printed %q", filepath.Base(p), e, out)
		}
		r, out = buildRunCfg(t, cfg)
		clean(t, r)
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, good) || out != "10 7\n" {
			t.Errorf("%s: the stored object was not repaired (%v), printed %q", filepath.Base(p), err, out)
		}
	}
}

// storedBindingKeys are the keys of the stored C import entries under dir
// (a translation's, whose payload is a JSON object; a system view's is an
// array), read from each entry's frame header.
func storedBindingKeys(t *testing.T, st *cache.Store, dir string) []source.Hash {
	t.Helper()
	var out []source.Hash
	root := filepath.Join(dir, "v1", string(cache.KindCImport))
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		kl := 0
		if err == nil && len(b) > 6 {
			kl = int(b[5])
		}
		if err != nil || len(b) < 6+kl+32 || string(b[:4]) != "MKC1" {
			return nil
		}
		var key source.Hash
		copy(key[:], b[6+kl:6+kl+32])
		if raw, ok, _ := st.Get(cache.KindCImport, key); ok && len(raw) > 0 && raw[0] == '{' {
			out = append(out, key)
		}
		return nil
	})
	return out
}

// TestCImportVerify_StaleBindings: a stored translation whose binding text
// differs from what the headers give now (the frame intact, so the store
// serves it) is one E0000 where "cache verify" under MK_CACHE_VERIFY, and
// the check reads the recomputed binding; a warm, unchanged cache verifies
// with no diagnostic.
func TestCImportVerify_StaleBindings(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, cobjVerifyFiles())
	cacheDir := t.TempDir()
	cfg := Config{Root: dir, Tools: tools, CacheDir: cacheDir}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	want := s.w.cimports.full[0]
	verify := cfg
	verify.CacheVerify = true
	vs, err := NewSession(verify)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, vs.Check())
	st, err := cache.Open(cacheDir, cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	keys := storedBindingKeys(t, st, cacheDir)
	if len(keys) != 1 {
		t.Fatalf("stored translations %v, want one", keys)
	}
	raw, _, _ := st.Get(cache.KindCImport, keys[0])
	var e map[string]any
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	mods, _ := e["Modules"].([]any)
	if len(mods) != 1 {
		t.Fatalf("stored modules %v", e["Modules"])
	}
	mods[0] = mods[0].(string) + "\nexport const KStale: i32 = 1\n"
	planted, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveFile(cache.KindCImport, keys[0]); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(cache.KindCImport, keys[0], planted); err != nil {
		t.Fatal(err)
	}
	stale, err := NewSession(verify)
	if err != nil {
		t.Fatal(err)
	}
	r := stale.Check()
	got := cacheVerifyFacts(r)
	if len(got) != 1 || !strings.Contains(got[0], "cache verify") || len(r.Report.Diags) != 1 {
		t.Fatalf("stale bindings: E0000s %q\n%s", got, r.Report.Text(r.Sources))
	}
	if stale.w.cimports.full[0] != want {
		t.Errorf("the verify check read the stored binding:\n%s", stale.w.cimports.full[0])
	}
}
