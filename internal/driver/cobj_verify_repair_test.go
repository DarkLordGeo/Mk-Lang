// Why: MK_CACHE_VERIFY reports a stored C import translation that differs
// from a fresh one, and it must also replace it, or the next build without
// verification reads the stale bindings again.
// What: TestCImportVerify_StaleRepaired and
// TestCImportVerify_StaleCandidateRepaired.
// How: a translation's stored entry is changed in place (its frame intact,
// so the store serves it); after one verify check the entry must hold the
// bytes it held before the change, a plain check must read the fresh
// binding from the store, and a second verify check must report nothing.

package driver

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"mk/internal/cache"
	"mk/internal/source"
)

// checkedSession is a session of cfg, checked, and its result.
func checkedSession(t *testing.T, cfg Config) (*Session, Result) {
	t.Helper()
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, s.Check()
}

// plantStale replaces the stored translation under key by the one stale
// derives from it, framed as the store frames it, and returns the payload
// it replaced.
func plantStale(t *testing.T, st *cache.Store, key source.Hash, stale func(e map[string]any)) []byte {
	t.Helper()
	raw, ok, err := st.Get(cache.KindCImport, key)
	if err != nil || !ok {
		t.Fatalf("stored translation %s: %v, %v", key, ok, err)
	}
	var e map[string]any
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	stale(e)
	planted, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(planted, raw) {
		t.Fatal("the planted entry equals the stored one")
	}
	if err := st.RemoveFile(cache.KindCImport, key); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(cache.KindCImport, key, planted); err != nil {
		t.Fatal(err)
	}
	return raw
}

// staleModules adds a declaration the header does not give to the stored
// binding text.
func staleModules(t *testing.T) func(e map[string]any) {
	return func(e map[string]any) {
		mods, _ := e["Modules"].([]any)
		if len(mods) != 1 {
			t.Fatalf("stored modules %v", e["Modules"])
		}
		mods[0] = mods[0].(string) + "\nexport const KStale: i32 = 1\n"
	}
}

// checkRepaired runs a verify check over the planted entry under key and
// then checks the store: the entry holds good again, a plain check reads
// the binding want from it, and a second verify check reports nothing.
func checkRepaired(t *testing.T, cfg Config, st *cache.Store, key source.Hash, good []byte, want string) {
	t.Helper()
	verify := cfg
	verify.CacheVerify = true
	_, r := checkedSession(t, verify)
	got := cacheVerifyFacts(r)
	if len(got) != 1 || !strings.Contains(got[0], "cache verify") || !strings.Contains(got[0], string(cache.KindCImport)) || len(r.Report.Diags) != 1 {
		t.Fatalf("stale translation: E0000s %q\n%s", got, r.Report.Text(r.Sources))
	}
	if raw, ok, err := st.Get(cache.KindCImport, key); err != nil || !ok || !bytes.Equal(raw, good) {
		t.Errorf("after the verify check the stored translation is not the fresh one (%v, %v):\n%s", ok, err, raw)
	}
	plain, r := checkedSession(t, cfg)
	clean(t, r)
	if !plain.w.cimports.hit || plain.w.cimports.full[0] != want {
		t.Errorf("a plain check after the verify check read (hit %v):\n%s", plain.w.cimports.hit, plain.w.cimports.full[0])
	}
	_, r = checkedSession(t, verify)
	if e := cacheVerifyFacts(r); len(e) > 0 {
		t.Errorf("a second verify check: %q", e)
	}
}

// TestCImportVerify_StaleRepaired: a stored translation whose binding text,
// or whose shim text, differs from what the headers give now is replaced by
// the fresh one when a verify check reports it.
func TestCImportVerify_StaleRepaired(t *testing.T) {
	tools := needTools(t)
	for _, tc := range []struct {
		name  string
		stale func(t *testing.T) func(e map[string]any)
	}{
		{"modules", staleModules},
		{"shim", func(t *testing.T) func(e map[string]any) {
			return func(e map[string]any) {
				shim, _ := e["Shim"].(string)
				if shim == "" {
					t.Fatal("the stored translation has no shim")
				}
				e["Shim"] = shim + "\nint k_stale(void) { return 1; }\n"
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, cobjVerifyFiles())
			cacheDir := t.TempDir()
			cfg := Config{Root: dir, Tools: tools, CacheDir: cacheDir}
			s, r := checkedSession(t, cfg)
			clean(t, r)
			want := s.w.cimports.full[0]
			st, err := cache.Open(cacheDir, cache.Options{})
			if err != nil {
				t.Fatal(err)
			}
			keys := storedBindingKeys(t, st, cacheDir)
			if len(keys) != 1 {
				t.Fatalf("stored translations %v, want one", keys)
			}
			good := plantStale(t, st, keys[0], tc.stale(t))
			checkRepaired(t, cfg, st, keys[0], good, want)
		})
	}
}

// TestCImportVerify_StaleCandidateRepaired: with two stored translations of
// one C import (the header edited and then restored), the stale entry of
// the files that hold now is the one replaced.
func TestCImportVerify_StaleCandidateRepaired(t *testing.T) {
	tools := needTools(t)
	files := cobjVerifyFiles()
	headerA := files["lib/k.h"]
	headerB := strings.Replace(headerA, "#define KVAL 7", "#define KVAL 777", 1)
	if headerB == headerA {
		t.Fatal("the header has no KVAL to edit")
	}
	dir := writeTree(t, files)
	cacheDir := t.TempDir()
	cfg := Config{Root: dir, Tools: tools, CacheDir: cacheDir}
	s, r := checkedSession(t, cfg)
	clean(t, r)
	want := s.w.cimports.full[0]
	st, err := cache.Open(cacheDir, cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	keysA := storedBindingKeys(t, st, cacheDir)
	if len(keysA) != 1 {
		t.Fatalf("stored translations %v, want one", keysA)
	}
	writeFiles(t, dir, map[string]string{"lib/k.h": headerB})
	sb, r := checkedSession(t, cfg)
	clean(t, r)
	if sb.w.cimports.full[0] == want {
		t.Fatal("the edited header gave the same binding")
	}
	if keys := storedBindingKeys(t, st, cacheDir); len(keys) != 2 {
		t.Fatalf("stored translations %v, want two", keys)
	}
	writeFiles(t, dir, map[string]string{"lib/k.h": headerA})
	good := plantStale(t, st, keysA[0], staleModules(t))
	checkRepaired(t, cfg, st, keysA[0], good, want)
}
