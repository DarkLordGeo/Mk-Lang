// Why: a var global's value may point at data built with EvalArena that
// safe code writes at run time: atomics and Atomic128 words in a slice,
// a struct in a slice holding an atomic, and a mut []u64 behind a Mutex.
// That data must be writable, and belong to that global and that slice
// alone, in every backend and profile.
//
// What: TestVarGlobalDataWritable.
//
// How: one program writes through every such path and prints what it
// reads back; it is built and run in dev, release and dev with
// --backend=native, on Windows and, under MK_LINUX=1, on Linux. The dev
// IR is checked too: the var's pointees are writable private globals,
// and every const's data stays private unnamed_addr constant. The native
// build must emit the program's own pack natively, so its data path is
// the one under test.

package driver

import (
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"mk/internal/types"
)

const varDataProgram = `import std.atomic

// Words is n atomic words holding first, first + 1 and so on, in a.
Words(a: &Arena, n: u64, first: u64): OutOfMemory![]atomic.Atomic[u64] {
    var xs := List[atomic.Atomic[u64]].New(a)
    for i in 0..n {
        try xs.Push(atomic.Atomic[u64].New(first + i))
    }
    return xs.Done()[..]
}

Pairs(a: &Arena): OutOfMemory![]atomic.Atomic128 {
    var xs := List[atomic.Atomic128].New(a)
    try xs.Push(atomic.Atomic128.New(1, 2))
    try xs.Push(atomic.Atomic128.New(3, 4))
    return xs.Done()[..]
}

struct Counter {
    name: str
    hits: atomic.Atomic[u64]
}

Counters(a: &Arena): OutOfMemory![]Counter {
    var xs := List[Counter].New(a)
    try xs.Push(Counter(name: "get", hits: atomic.Atomic[u64].New(0)))
    try xs.Push(Counter(name: "put", hits: atomic.Atomic[u64].New(0)))
    return xs.Done()[..]
}

struct Stats {
    hits: []atomic.Atomic[u64]
    misses: []atomic.Atomic[u64]
}

Twice(a: &Arena): OutOfMemory!Stats {
    xs := try Words(a, 2, 0)
    return Stats(hits: xs, misses: xs)
}

Numbers(a: &Arena): OutOfMemory!mut []u64 {
    var xs := List[u64].New(a)
    try xs.Push(1)
    try xs.Push(2)
    try xs.Push(3)
    return xs.Done()
}

const K: []u64 = [1, 2, 3]

var P: []atomic.Atomic128 = Pairs(EvalArena()).Must()
var A: []atomic.Atomic[u64] = Words(EvalArena(), 2, 0).Must()
var B: []atomic.Atomic[u64] = Words(EvalArena(), 2, 0).Must()
var C: []Counter = Counters(EvalArena()).Must()
var S: Stats = Stats(hits: Words(EvalArena(), 2, 0).Must(), misses: Words(EvalArena(), 2, 0).Must())
var T: Stats = Twice(EvalArena()).Must()
var M: Mutex[mut []u64] = Mutex.New(Numbers(EvalArena()).Must())

export Main(sys: &System): WriteError!void {
    p := P[1].Load(atomic.SeqCst)
    P[0].Store(7, 8, atomic.Release)
    q := P[0].Swap(9, 10, atomic.SeqCst)
    r := P[1].CompareExchange(3, 4, 5, 6, atomic.SeqCst, atomic.Relaxed)
    s := P[0].Load(atomic.Relaxed)
    u := P[1].Load(atomic.Acquire)
    try sys.Print("pairs {a} {b} {c} {d} {e} {f} {g} {h} {i}\n", (a: p.lo, b: p.hi, c: q.lo, d: q.hi, e: r.ok, f: s.lo, g: s.hi, h: u.lo, i: u.hi))
    A[1].Store(5, atomic.SeqCst)
    _ = A[0].FetchAdd(2, atomic.SeqCst)
    try sys.Print("globals {a} {b} {c} {d}\n", (a: A[0].Load(atomic.SeqCst), b: A[1].Load(atomic.SeqCst), c: B[0].Load(atomic.SeqCst), d: B[1].Load(atomic.SeqCst)))
    _ = C[1].hits.FetchAdd(3, atomic.Relaxed)
    try sys.Print("counters {a}={b} {c}={d}\n", (a: C[0].name, b: C[0].hits.Load(atomic.Relaxed), c: C[1].name, d: C[1].hits.Load(atomic.Relaxed)))
    S.hits[0].Store(4, atomic.SeqCst)
    T.hits[1].Store(6, atomic.SeqCst)
    try sys.Print("stats {a} {b} {c} {d}\n", (a: S.hits[0].Load(atomic.SeqCst), b: S.misses[0].Load(atomic.SeqCst), c: T.hits[1].Load(atomic.SeqCst), d: T.misses[1].Load(atomic.SeqCst)))
    var g := M.Lock(sys.io) else {
        return
    }
    xs := g.Mut()
    xs[0] = 9
    v := xs[0] + xs[2]
    g.Unlock()
    try sys.Print("plain {a} {b}\n", (a: v, b: K[0] + K[2]))
}
`

// varDataWant is what the program prints: every write lands, A and B do
// not share words, S's two slices do not either although they are equal,
// T's two slices, one list twice in the value, are a copy each, and the
// const K equal to M's data keeps its 1 and 3.
const varDataWant = "pairs 3 4 7 8 true 9 10 5 6\n" +
	"globals 2 5 0 1\n" +
	"counters get=0 put=3\n" +
	"stats 4 0 6 1\n" +
	"plain 12 4\n"

func TestVarGlobalDataWritable(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, map[string]string{
		"pkg.mk":  auditPkgManifest("vardata"),
		"main.mk": varDataProgram,
	})
	modes := []struct {
		name    string
		profile types.Profile
		backend BackendMode
	}{
		{"Dev", types.Dev, BackendLLVM},
		{"Release", types.Release, BackendLLVM},
		{"Native", types.Dev, BackendNative},
	}
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		if target.OS == types.OSLinux && !linuxRun() {
			continue
		}
		for _, m := range modes {
			t.Run(target.Name+"/"+m.name, func(t *testing.T) {
				var mu sync.Mutex
				var events []PackEvent
				lls := map[string]string{}
				cfg := Config{Root: dir, CacheDir: t.TempDir(), Target: target, Profile: m.profile, Backend: m.backend, Tools: tools}
				cfg.TestHooks.OnPack = func(ev PackEvent) {
					mu.Lock()
					events = append(events, ev)
					mu.Unlock()
				}
				if m.name == "Dev" {
					cfg.TestHooks.OnLL = func(name, ll string) {
						mu.Lock()
						lls[name] = ll
						mu.Unlock()
					}
				}
				s, err := NewSession(cfg)
				if err != nil {
					t.Fatal(err)
				}
				res, paths, err := s.Build(filepath.Join(t.TempDir(), "app"+exeSuffix(target)))
				clean(t, res)
				if err != nil || len(paths) != 1 {
					t.Fatalf("build: err=%v paths=%v", err, paths)
				}
				stdout, stderr, code := runExe(t, target, paths[0], "")
				if code != 0 || stdout != varDataWant {
					t.Fatalf("exit %d\nstdout:\n%s\nwant:\n%s\nstderr:\n%s", code, stdout, varDataWant, stderr)
				}
				if m.backend == BackendNative {
					native := false
					for _, ev := range events {
						native = native || ev.Native && strings.HasPrefix(ev.First, "main.")
					}
					if !native {
						t.Fatalf("the program's pack was not emitted natively: %+v", events)
					}
				}
				if m.name == "Dev" {
					checkVarDataIR(t, lls)
				}
			})
		}
	}
}

// checkVarDataIR: the program's pack defines writable private copies for
// the var globals' pointees (seven slices of atomics and Atomic128 words,
// the [2]Counter array, M's [3]u64), and every const datum of every pack
// is still private unnamed_addr constant.
func checkVarDataIR(t *testing.T, lls map[string]string) {
	t.Helper()
	def := regexp.MustCompile(`(?m)^@(mk\.[cv]\.[^ ]+) = (.*)$`)
	copies := 0
	for name, ll := range lls {
		for _, d := range def.FindAllStringSubmatch(ll, -1) {
			switch {
			case strings.HasPrefix(d[1], "mk.c."):
				if !strings.HasPrefix(d[2], "private unnamed_addr constant ") {
					t.Errorf("%s: const datum @%s is not read-only: %s", name, d[1], d[2])
				}
			case strings.HasPrefix(d[2], "private global "):
				copies++
			}
		}
	}
	if copies < 9 {
		t.Errorf("%d writable copies of var data, want at least 9", copies)
	}
}
