// Why: Signature.SharedBeforeFail is computed by stage 7 from a body, and the
// verdict at every instance of the function hangs on it, so an edit of the
// body alone must reach callers in its own module and in importers, and a
// warm build must not keep the verdict of the old body.
//
// What: TestFuncCacheSharedBeforeFailFlip.
//
// How: module lib holds Run[T] and the method Hold[T].Run, whose bodies
// toggle between failing before and after a shared borrow of their
// by-value T, a forwarder Fwd that never changes, and same-module callers;
// module app calls them from outside. Each step is checked warm; then, with
// only Unrelated's body changed, warm again (lib's generics and its callers
// that do not change come from the function cache, app from the module
// cache or the function cache), with MK_CACHE_VERIFY=1, and cold.

package driver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// sharedLib is module lib; BODY and HOLD are the bodies of Run and
// Hold[T].Run, STAMP the value Unrelated returns.
const sharedLib = `import std.atomic

export error Full

export linear struct Tok {
    id: int
}

Spend(r: Tok) {
    Tok(id: _) := r
}

export interface Drainer {
    Drain(&self)
    Close(self)
}

export linear view struct W {
    s: atomic.Spin[?Tok]
}

impl Drainer for W {
    Drain(&self) {
        var g := self.s.Lock()
        v := Replace(g.Mut(), none)
        g.Unlock()
        match v {
            some(r) {
                Spend(r)
            }
            none {}
        }
    }

    Close(self) {
        W(s) := self
        match s.Into() {
            some(r) {
                Spend(r)
            }
            none {}
        }
    }
}

export view struct N {
    s: atomic.Spin[i32]
}

impl Drainer for N {
    Drain(&self) {
        var g := self.s.Lock()
        *g.Mut() = 0
        g.Unlock()
    }

    Close(self) {
        N(s: _) := self
    }
}

export MakeW(): W {
    return W(s: atomic.Spin[?Tok].New(some(Tok(id: 1))))
}

export MakeN(): N {
    return N(s: atomic.Spin[i32].New(1))
}

export Run[T: Drainer](x: T, room: bool): Full!void {
BODY
}

export Fwd[T: Drainer](x: T, room: bool): Full!void {
    try Run(x, room)
}

export struct Hold[T: Drainer] {
    a: T
}

export MakeHold[T: Drainer](a: T): Hold[T] {
    return Hold[T](a: a)
}

export Hold[T].Run(self, room: bool): Full!void {
HOLD
}

export Hold[T].Close(self) {
    Hold(a) := self
    a.Close()
}

export LocalRun(room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try Run(w, room) // <- E0411
}

export LocalFwd(room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try Fwd(w, room) // <- E0411
}

export LocalValue(room: bool): Full!void {
    f := Run[W] // <- E0411
    w := MakeW()
    onerr w.Close()
    try f(w, room)
}

export LocalPlain(room: bool): Full!void {
    n := MakeN()
    onerr n.Close()
    try Fwd(n, room)
}

export Unrelated(): int {
    return STAMP
}
`

// sharedApp is module app, which calls lib's generics from outside.
const sharedApp = `import lib

export CallerRun(room: bool): lib.Full!void {
    w := lib.MakeW()
    onerr w.Close()
    try lib.Run(w, room) // <- E0411
}

export CallerFwd(room: bool): lib.Full!void {
    w := lib.MakeW()
    onerr w.Close()
    try lib.Fwd(w, room) // <- E0411
}

export CallerValue(room: bool): lib.Full!void {
    f := lib.Run[lib.W] // <- E0411
    w := lib.MakeW()
    onerr w.Close()
    try f(w, room)
}

export CallerHold(room: bool): lib.Full!void {
    h := lib.MakeHold(lib.MakeW())
    onerr h.Close()
    try h.Run(room) // <- E0411
}

export CallerPlain(room: bool): lib.Full!void {
    n := lib.MakeN()
    onerr n.Close()
    try lib.Fwd(n, room)
}
`

// The two bodies of Run and of Hold[T].Run: failing first changes nothing
// before the error exit; draining first changes T's cell before it.
const (
	sharedRunSafe   = "    if !room {\n        fail Full\n    }\n    x.Drain()\n    x.Close()"
	sharedRunDrain  = "    x.Drain()\n    if !room {\n        fail Full\n    }\n    x.Close()"
	sharedHoldSafe  = "    if !room {\n        fail Full\n    }\n    self.a.Drain()\n    Hold(a) := self\n    a.Close()"
	sharedHoldDrain = "    self.a.Drain()\n    if !room {\n        fail Full\n    }\n    Hold(a) := self\n    a.Close()"
)

// sharedMarked is every "file:line:E0411" a marker names in the two modules.
func sharedMarked(lib, app string) []string {
	var out []string
	for _, f := range []struct{ name, text string }{{"lib.mk", lib}, {"app.mk", app}} {
		for i, l := range strings.Split(f.text, "\n") {
			if strings.Contains(l, "// <- E0411") {
				out = append(out, fmt.Sprintf("%s:%d:E0411", f.name, i+1))
			}
		}
	}
	slices.Sort(out)
	return out
}

// fileLineCodes is a result's diagnostics as sorted "file:line:code".
func fileLineCodes(r Result) []string {
	var out []string
	for _, l := range baseLines(r) {
		parts := strings.Split(l, ":")
		if len(parts) >= 4 {
			out = append(out, parts[0]+":"+parts[1]+":"+parts[len(parts)-1])
		}
	}
	slices.Sort(out)
	return out
}

// TestFuncCacheSharedBeforeFailFlip: editing only Run's and Hold[T].Run's
// bodies flips E0411 at every instance with T = W, in lib and in app,
// through the unchanged Fwd and at a fn value, both ways, warm as cold and
// under MK_CACHE_VERIFY=1; a warm rebuild after an edit of Unrelated alone
// takes lib's generics and the callers whose verdict never changes from the
// cache, with the same verdict.
func TestFuncCacheSharedBeforeFailFlip(t *testing.T) {
	libOf := func(drain bool, stamp int) string {
		run, hold := sharedRunSafe, sharedHoldSafe
		if drain {
			run, hold = sharedRunDrain, sharedHoldDrain
		}
		s := strings.Replace(sharedLib, "BODY", run, 1)
		s = strings.Replace(s, "HOLD", hold, 1)
		return strings.Replace(s, "STAMP", fmt.Sprint(stamp), 1)
	}
	dir := writeTree(t, pkgFiles(map[string]string{"lib/lib.mk": libOf(false, 0), "app/app.mk": sharedApp}))
	cfg := Config{Root: dir, CacheDir: t.TempDir(), Target: types.X86_64Windows}
	libPath := filepath.Join(dir, "lib", "lib.mk")
	write := func(drain bool, stamp int) {
		if err := os.WriteFile(libPath, []byte(libOf(drain, stamp)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	marked := sharedMarked(libOf(true, 0), sharedApp)
	if len(marked) != 7 {
		t.Fatalf("markers %q, want 7", marked)
	}
	// lib's generics, whose SharedBeforeFail is non-empty after a draining
	// body, and a caller of theirs whose verdict never changes.
	reused := []string{"lib.Run", "lib.Fwd", "lib.LocalPlain"}
	for i, drain := range []bool{false, true, false, true} {
		write(drain, 2*i)
		var want []string
		if drain {
			want = marked
		}
		warm := frontCheck(t, cfg)
		if got := fileLineCodes(warm); !slices.Equal(got, want) {
			t.Fatalf("step %d (drain %t), warm: %q, want %q\n%s", i+1, drain, got, want, warm.Report.Text(warm.Sources))
		}
		write(drain, 2*i+1)
		again := frontCheck(t, cfg)
		if got := fileLineCodes(again); !slices.Equal(got, want) {
			t.Errorf("step %d (drain %t), warm after Unrelated: %q, want %q\n%s", i+1, drain, got, want, again.Report.Text(again.Sources))
		}
		hit := pkgKeysOnly(again.Trace.ItemsFromCache)
		for _, k := range reused {
			if !slices.Contains(hit, k) {
				t.Errorf("step %d (drain %t), warm after Unrelated: %s not from the cache; from the cache: %q", i+1, drain, k, hit)
			}
		}
		if !slices.Contains(hit, "app.CallerPlain") && !slices.Contains(again.Trace.ModulesFromCache, "app") {
			t.Errorf("step %d (drain %t), warm after Unrelated: app rechecked; from the cache: %q, modules %q", i+1, drain, hit, again.Trace.ModulesFromCache)
		}
		cold := frontCheck(t, Config{Root: dir, CacheDir: t.TempDir(), Target: cfg.Target})
		if !bytes.Equal(jsonOf(t, again), jsonOf(t, cold)) {
			t.Errorf("step %d (drain %t): warm JSON differs from cold:\nwarm: %s\ncold: %s", i+1, drain, jsonOf(t, again), jsonOf(t, cold))
		}
		t.Run(fmt.Sprintf("verify-step-%d", i+1), func(t *testing.T) {
			t.Setenv("MK_CACHE_VERIFY", "1")
			v := frontCheck(t, cfg)
			if got := fileLineCodes(v); !slices.Equal(got, want) {
				t.Errorf("MK_CACHE_VERIFY=1: %q, want %q\n%s", got, want, v.Report.Text(v.Sources))
			}
		})
	}
}
