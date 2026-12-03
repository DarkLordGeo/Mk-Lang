// Why: sync.SharedArena's arena and box must be freed by exactly the last
// Free, whatever the order and whichever task frees, a value rebuilt from
// the current one and swapped in many times must not pile up, and a build
// that refuses must leave nothing behind.
// What: blocks over New, Next, Clone, With, WithView and Free: in one task
// and in 8; a refused Next; a version another task holds until it frees
// it; a wrapper that hands its callers a view through WithView and takes
// their literal; readers cloning the current version under an atomic.Spin
// while a writer swaps in the next; and a Next-and-replace loop whose live
// heap bytes stay flat while a reader pins the previous value.
// How: run by `mk test --std=std.sync` (TestSTDSYNC_TestBlocks) in a child
// process with leak detection; rt.LiveAllocations measures the heap. The
// compile-time guarantees (a build that keeps ctx's memory, a With
// callback that stores the value into ctx, side or a global, a handle never
// freed, a Ref) and the panic on a linear T are Go tests
// (std-sync_sharedarena_test.go).

import std.atomic
import std.rt

struct Names {
    epoch: u64
    names: []str
}

struct Seed {
    epoch: u64
    prev: []str
    extra: str
}

const NoNames: []str = []
const AB: []str = ["a", "b"]

// BuildNames copies prev and extra into a: the result borrows a alone.
BuildNames(a: &Arena, s: mut Seed): OutOfMemory!Names from a {
    var xs := try List[str].WithCapacity(a, s.prev.Len() + 1)
    for n in s.prev {
        try xs.Push(try a.Dup(n))
    }
    try xs.Push(try a.Dup(s.extra))
    return Names(epoch: s.epoch, names: xs.Done()[..])
}

struct Seen {
    ok: bool
    n: int
    epoch: u64
}

struct Probe {
    i: int
    want: str
    out: Seen
}

// Has records whether name i is want, how many names there are, and the epoch.
Has(v: &Names, side: int, p: mut Probe) *p into p {
    _ = side
    p.out = Seen(ok: p.i < v.names.Len() && v.names[p.i] == p.want, n: v.names.Len(), epoch: v.epoch)
}

// Look runs Has on p's value.
Look(p: &SharedArena[Names], i: int, want: str): Seen {
    var pr := Probe(i: i, want: want, out: Seen(ok: false, n: 0, epoch: 0))
    p.With(0, mut pr, Has)
    return pr.out
}

// Fresh makes a first handle holding prev and extra at epoch.
Fresh(h: &Heap, epoch: u64, prev: []str, extra: str): OutOfMemory!SharedArena[Names] {
    var seed := Seed(epoch: epoch, prev: prev, extra: extra)
    return try SharedArena[Names].New[Seed, OutOfMemory](h, mut seed, BuildNames)
}

test "SharedArena: Clone and Free; the last handle frees the arena and the box" (sys: &System) {
    base := rt.LiveAllocations().bytes
    p := try Fresh(sys.heap, 1, NoNames, "orders")
    q := p.Clone()
    r := Look(&p, 0, "orders")
    Assert(r.ok && r.n == 1)
    p.Free()
    Assert(rt.LiveAllocations().bytes > base)
    Assert(Look(&q, 0, "orders").epoch == 1)
    q.Free()
    Assert(rt.LiveAllocations().bytes == base)
}

ReadNames(p: SharedArena[Names], io: Io) {
    io.Yield() else {}
    r := Look(&p, 2, "c")
    Assert(r.ok && r.n == 3)
    p.Free()
}

test "SharedArena: 8 tasks each free their own handle" (sys: &System) {
    for _ in 0..20 {
        p := try Fresh(sys.heap, 2, AB, "c")
        scope s := sys.io.Scope() {
            for _ in 0..8 {
                s.go ReadNames(p.Clone(), sys.io)
            }
            // Main's handle goes first, inside the scope, so the last Free
            // runs in whichever task ends last.
            p.Free()
        }
    }
}

error Refused(at: int)

struct Change {
    epoch: u64
    extra: str
    refuse: bool
    built: int
}

// NextNames copies v's first 8 names and c.extra into a, or refuses: the
// result borrows a alone.
NextNames(a: &Arena, v: &Names, c: mut Change): Refused|OutOfMemory!Names from a {
    if c.refuse {
        fail Refused(at: v.names.Len())
    }
    n := if v.names.Len() < 8 { v.names.Len() } else { 8 }
    var seed := Seed(epoch: c.epoch, prev: v.names[..n], extra: c.extra)
    c.built += 1
    return try BuildNames(a, mut seed)
}

test "SharedArena: a refused Next makes nothing and leaves the handle as it was" (sys: &System) {
    p := try Fresh(sys.heap, 3, AB, "c")
    base := rt.LiveAllocations().bytes
    var c := Change(epoch: 4, extra: "d", refuse: true, built: 0)
    match p.Next[Change, Refused | OutOfMemory](mut c, NextNames) {
        ok(q) {
            q.Free()
            Assert(false)
        }
        err(Refused(at)) { Assert(at == 3) }
        err(OutOfMemory) { Assert(false) }
    }
    Assert(rt.LiveAllocations().bytes == base)
    r := Look(&p, 2, "c")
    Assert(r.ok && r.n == 3 && r.epoch == 3)
    p.Free()
}

// Hold keeps its handle until gate opens, then reads and frees it.
Hold(p: SharedArena[Names], gate: &atomic.AtomicInt, io: Io) {
    for gate.Load() == 0 {
        io.Yield() else {}
    }
    Assert(Look(&p, 0, "held").epoch == 5)
    p.Free()
}

test "SharedArena: a version another task holds lives until that task frees it" (sys: &System) {
    base := rt.LiveAllocations().bytes
    gate := atomic.AtomicInt.New(0)
    scope s := sys.io.Scope() {
        p := Fresh(sys.heap, 5, NoNames, "held") else {
            Assert(false)
            return
        }
        s.go Hold(p.Clone(), &gate, sys.io)
        p.Free()
        // Only the other task's handle keeps the version alive now.
        Assert(rt.LiveAllocations().bytes > base)
        _ = gate.Add(1)
    }
    Assert(rt.LiveAllocations().bytes == base)
}

// Picked is what a wrapper hands its callers: one name of the shared
// value, chosen by the wrapper's own field.
struct Picked {
    name: str
    epoch: u64
}

// PickAt makes the view: name i of v.
PickAt(v: &Names, i: int): Picked from v {
    return Picked(name: if i < v.names.Len() { v.names[i] } else { "" }, epoch: v.epoch)
}

// Picker wraps a handle and gives its callers name `at` only.
struct Picker {
    h: SharedArena[Names]
    at: int
}

Picker.With[C](&self, ctx: mut C, const f: fn(p: &Picked, side: int, ctx: mut C) *ctx into ctx) *ctx into ctx {
    self.h.WithView(self.at, PickAt, 0, ctx, f)
}

test "SharedArena: a wrapper's const callback through WithView takes the caller's literal" (sys: &System) {
    p := try Fresh(sys.heap, 6, AB, "c")
    w := Picker(h: p, at: 1)
    want := "b"
    var hits := 0
    var d := 0
    w.With(mut d, fn(x: &Picked, side: int, c: mut int) {
        if x.name == want && x.epoch == 6 {
            hits += 1
        }
    })
    Assert(hits == 1)
    Picker(h, at: _) := w
    h.Free()
}

// Current is a writer's current version behind a Spin: readers clone it
// under the lock, so a clone never races the swap that frees the old one.
mut view struct Current {
    cur: atomic.Spin[SharedArena[Names]]
}

Current.Pin(&self): SharedArena[Names] {
    g := self.cur.Lock()
    p := g.Ref().Clone()
    g.Unlock()
    return p
}

Current.Swap(&self, x: SharedArena[Names]) {
    var g := self.cur.Lock()
    old := Replace(mut *g.Mut(), x)
    g.Unlock()
    old.Free()
}

// Readers pin the current version, check it, and free it, n times.
Readers(c: &Current, n: int, bad: &atomic.AtomicInt, io: Io) {
    var last: u64 = 0
    for _ in 0..n {
        p := c.Pin()
        r := Look(&p, 0, "t0")
        if !r.ok || r.epoch < last {
            _ = bad.Add(1)
        }
        last = r.epoch
        p.Free()
        io.Yield() else {}
    }
}

test "SharedArena: readers clone the current version under a Spin while a writer swaps" (sys: &System) {
    names: [2]str = ["t0", "t1"]
    first := try Fresh(sys.heap, 0, names[..], "s")
    base := rt.LiveAllocations().bytes
    c := Current(cur: atomic.Spin[SharedArena[Names]].New(first))
    bad := atomic.AtomicInt.New(0)
    scope s := sys.io.Scope() {
        for _ in 0..4 {
            s.go Readers(&c, 500, &bad, sys.io)
        }
        for i in 0..2000 {
            p := c.Pin()
            var ch := Change(epoch: Trunc[u64](i + 1), extra: "s", refuse: false, built: 0)
            next := p.Next[Change, Refused | OutOfMemory](mut ch, NextNames) else {
                p.Free()
                Assert(false)
                break
            }
            p.Free()
            c.Swap(next)
            sys.io.Yield() else {}
        }
    }
    Assert(bad.Load() == 0)
    // Only the current version is left: as many live bytes as the first.
    Assert(rt.LiveAllocations().bytes == base)
    Current(cur) := c
    cur.Into().Free()
    Assert(rt.LiveAllocations().bytes < base)
}

test "SharedArena: 100000 Next-and-replace rounds keep the heap flat" (sys: &System) {
    names: [8]str = ["t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7"]
    var cur := try Fresh(sys.heap, 0, names[..], "stats")
    var base := 0
    for i in 0..100000 {
        if i == 1000 {
            base = rt.LiveAllocations().bytes
        }
        // A reader pins the current value across the replace.
        held := cur.Clone()
        var c := Change(epoch: Trunc[u64](i + 1), extra: "stats", refuse: false, built: 0)
        fresh := cur.Next[Change, Refused | OutOfMemory](mut c, NextNames) else {
            held.Free()
            cur.Free()
            Assert(false)
            return
        }
        Assert(c.built == 1)
        old := Replace(mut cur, fresh)
        old.Free()
        Assert(Look(&held, 7, "t7").epoch == Trunc[u64](i))
        held.Free()
    }
    Assert(Look(&cur, 8, "stats").epoch == 100000)
    Assert(rt.LiveAllocations().bytes == base)
    cur.Free()
}
