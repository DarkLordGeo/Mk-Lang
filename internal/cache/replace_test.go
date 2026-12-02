// Why: a Replacing view writes over content-addressed entries, which the
// store otherwise never does, so each case where it must still keep an
// entry, or must count on the Store it came from, is pinned.
// What: TestReplacing_ReplacesOtherPayload, TestReplacing_EqualPayload,
// TestReplacing_KeepsCollidingKey, TestReplacing_ReadOnly and
// TestReplacing_OpenEntry.
// How: entries put through an opened Store, then put again through its
// Replacing view, with the store's counters and the entry's bytes and mark
// read back.

package cache

import (
	"os"
	"runtime"
	"sync"
	"testing"
	"time"
)

// TestReplacing_ReplacesOtherPayload: the view's Put replaces an entry that
// verifies but holds another payload, counts the bytes on the Store it came
// from, and leaves the Store's own Put first-wins.
func TestReplacing_ReplacesOtherPayload(t *testing.T) {
	t.Parallel()
	s := openTest(t, Options{})
	k := testKey(1)
	if err := s.Put(KindCImport, k, []byte("stale")); err != nil {
		t.Fatal(err)
	}
	before := s.put.Load()
	r := s.Replacing()
	if err := r.Put(KindCImport, k, []byte("fresh")); err != nil {
		t.Fatal(err)
	}
	if got, ok := mustGet(t, s, KindCImport, k); !ok || string(got) != "fresh" {
		t.Errorf("after the view's Put: %q, %v; want fresh", got, ok)
	}
	if n, want := s.put.Load()-before, int64(len(encodeFrame(KindCImport, k, []byte("fresh")))); n != want {
		t.Errorf("the store counted %d bytes, want %d", n, want)
	}
	if n := r.put.Load(); n != 0 {
		t.Errorf("the view kept a count of its own: %d", n)
	}
	if rr := r.Replacing(); rr.acct() != s {
		t.Error("a view of a view counts elsewhere than the opened Store")
	}
	if err := s.Put(KindCImport, k, []byte("third")); err != nil {
		t.Fatal(err)
	}
	if got, ok := mustGet(t, s, KindCImport, k); !ok || string(got) != "fresh" {
		t.Errorf("the store's own Put replaced an entry: %q, %v", got, ok)
	}
}

// TestReplacing_EqualPayload: an entry that already holds the payload is
// not written again, and is marked as a Get hit marks it.
func TestReplacing_EqualPayload(t *testing.T) {
	t.Parallel()
	clk := newClock()
	s := openTest(t, Options{Now: clk.Now})
	k := testKey(2)
	if err := s.Put(KindFunc, k, []byte("same")); err != nil {
		t.Fatal(err)
	}
	p := s.entryPath(KindFunc, k)
	old := clk.Now().Add(-2 * TouchInterval)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	before := s.put.Load()
	if err := s.Replacing().Put(KindFunc, k, []byte("same")); err != nil {
		t.Fatal(err)
	}
	if n := s.put.Load() - before; n != 0 {
		t.Errorf("an equal payload was written again (%d bytes)", n)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().After(old.Add(time.Minute)) {
		t.Errorf("the entry was not marked: mtime %v", fi.ModTime())
	}
}

// TestReplacing_KeepsCollidingKey: an entry of another key with the same
// name is kept, as the Store's own Put keeps it.
func TestReplacing_KeepsCollidingKey(t *testing.T) {
	t.Parallel()
	s := openTest(t, Options{})
	k1 := testKey(3)
	k2 := k1
	k2[31] ^= 0xff
	if k1.Trunc128() != k2.Trunc128() || k1 == k2 {
		t.Fatal("bad forged key")
	}
	if err := s.Put(KindFunc, k1, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := s.Replacing().Put(KindFunc, k2, []byte("two")); err != nil {
		t.Fatal(err)
	}
	if got, ok := mustGet(t, s, KindFunc, k1); !ok || string(got) != "one" {
		t.Errorf("the first key's entry was replaced: %q, %v", got, ok)
	}
	if _, ok := mustGet(t, s, KindFunc, k2); ok {
		t.Error("the colliding key hit")
	}
}

// TestReplacing_ReadOnly: a read-only Store's view writes nothing.
func TestReplacing_ReadOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	k := testKey(4)
	if err := s.Put(KindFunc, k, []byte("kept")); err != nil {
		t.Fatal(err)
	}
	ro, err := Open(dir, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := ro.Replacing().Put(KindFunc, k, []byte("other")); err != nil {
		t.Fatal(err)
	}
	if got, ok := mustGet(t, s, KindFunc, k); !ok || string(got) != "kept" {
		t.Errorf("a read-only view wrote: %q, %v", got, ok)
	}
}

// TestReplacing_OpenEntry: on Windows an entry held open cannot be renamed
// over, so the view's write is dropped, logged and counted on the Store it
// came from, and the entry stays as it was; elsewhere it is replaced.
func TestReplacing_OpenEntry(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var logged []string
	s := openTest(t, Options{Logf: func(f string, a ...any) {
		mu.Lock()
		logged = append(logged, f)
		mu.Unlock()
	}})
	k := testKey(5)
	if err := s.Put(KindFunc, k, []byte("old")); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(s.entryPath(KindFunc, k))
	if err != nil {
		t.Fatal(err)
	}
	perr := s.Replacing().Put(KindFunc, k, []byte("new"))
	f.Close()
	if perr != nil {
		t.Fatalf("Put over an open entry: %v", perr)
	}
	got, ok := mustGet(t, s, KindFunc, k)
	if runtime.GOOS != "windows" {
		if !ok || string(got) != "new" {
			t.Errorf("after the view's Put: %q, %v; want new", got, ok)
		}
		return
	}
	mu.Lock()
	n := len(logged)
	mu.Unlock()
	if !ok || string(got) != "old" || s.Dropped() != 1 || n != 1 {
		t.Errorf("entry %q, %v; dropped %d, logged %d; want old kept, one drop logged on the store", got, ok, s.Dropped(), n)
	}
}
