// Why: an atomic.Atomic128 in a user program, a `var` global or a field
// after a byte, must be read and written whole by tasks that run on every
// carrier the machine has.
//
// What: a program that swaps a global Atomic128, uses one in a struct after
// a u8 and an array of them from mem.Zeroed, runs 4 writers against 4
// readers that count torn pairs, and 8 tasks that count across the carry
// from lo into hi with compare-exchange loops.
//
// How: atomic128.cases runs it dev and release on each x86_64 target, with
// the default carrier count, so readers and writers share cores; every pair
// written has hi == Mix(lo), so a torn read breaks the relation. Each
// operation also checks that the word is one aligned 16-byte block.

import std.atomic
import std.mem

struct Holder {
    tag: u8
    a: atomic.Atomic128
}

var Global: atomic.Atomic128 = atomic.Atomic128.New(5, 6)

// Mix is the hi half of every consistent pair for its lo half.
Mix(lo: u64): u64 {
    return lo *% 0x9E3779B97F4A7C15 +% 0x632BE59BD9B4E019
}

// Writer stores, swaps and compare-exchanges consistent pairs, and counts
// any torn pair a swap or compare-exchange returns.
Writer(io: Io, x: &atomic.Atomic128, bad: &atomic.Atomic[i64], done: &atomic.Atomic[i64], k: u64) {
    for i in 0..50000 {
        n: u64 = Cast[u64](i)
        lo := (k << 32) | (n *% 0x10001)
        if n % 3 == 0 {
            x.Store(lo, Mix(lo), atomic.Release)
        } else if n % 3 == 1 {
            old := x.Swap(lo, Mix(lo), atomic.AcqRel)
            if old.hi != Mix(old.lo) {
                _ = bad.FetchAdd(1, atomic.Relaxed)
            }
        } else {
            cur := x.Load(atomic.Relaxed)
            r := x.CompareExchange(cur.lo, cur.hi, lo, Mix(lo), atomic.SeqCst, atomic.Acquire)
            if r.hi != Mix(r.lo) {
                _ = bad.FetchAdd(1, atomic.Relaxed)
            }
        }
        if i % 1000 == 0 {
            io.Yield() else {}
        }
    }
    _ = done.FetchAdd(1, atomic.Release)
}

// Reader loads the word until the 4 writers are done and counts torn
// pairs.
Reader(io: Io, x: &atomic.Atomic128, bad: &atomic.Atomic[i64], done: &atomic.Atomic[i64]) {
    var n := 0
    for done.Load(atomic.Acquire) != 4 {
        p := x.Load(atomic.Acquire)
        if p.hi != Mix(p.lo) {
            _ = bad.FetchAdd(1, atomic.Relaxed)
        }
        n += 1
        if n % 1000 == 0 {
            io.Yield() else {}
        }
    }
}

// Inc adds 1 to a 128-bit count 3000 times with compare-exchange loops.
Inc(io: Io, x: &atomic.Atomic128) {
    for i in 0..3000 {
        var cur := x.Load(atomic.Relaxed)
        for {
            lo := cur.lo +% 1
            hi := if lo == 0 { cur.hi + 1 } else { cur.hi }
            r := x.CompareExchange(cur.lo, cur.hi, lo, hi, atomic.AcqRel, atomic.Relaxed)
            if r.ok {
                break
            }
            cur = (lo: r.lo, hi: r.hi)
        }
        if i % 97 == 0 {
            io.Yield() else {}
        }
    }
}

export Main(sys: &System): WriteError!void {
    old := Global.Swap(7, 8, atomic.SeqCst)
    now := Global.Load(atomic.Acquire)
    try sys.Print("global {a} {b} -> {c} {d}\n", (a: old.lo, b: old.hi, c: now.lo, d: now.hi))
    h := Holder(tag: 1, a: atomic.Atomic128.New(3, 4))
    hp := h.a.Swap(9, 10, atomic.AcqRel)
    try sys.Print("field {t} {a} {b}, size {s} align {g}\n", (t: h.tag, a: hp.lo, b: hp.hi, s: SizeOf[Holder](), g: AlignOf[atomic.Atomic128]()))
    zs := mem.Zeroed[[3]atomic.Atomic128]()
    var zsum: u64 = 0
    for i in 0..3 {
        z := zs[i].Swap(1, 2, atomic.SeqCst)
        zsum += z.lo + z.hi + zs[i].Load(atomic.Relaxed).hi
    }
    try sys.Print("zeroed {z}\n", (z: zsum))

    x := atomic.Atomic128.New(0, Mix(0))
    bad := atomic.Atomic[i64].New(0)
    done := atomic.Atomic[i64].New(0)
    scope s := sys.io.Scope() {
        for k in 0..4 {
            s.go Writer(sys.io, &x, &bad, &done, Cast[u64](k) + 1)
        }
        for _ in 0..4 {
            s.go Reader(sys.io, &x, &bad, &done)
        }
    }
    try sys.Print("torn {n}\n", (n: bad.Load(atomic.Relaxed)))

    c := atomic.Atomic128.New(18446744073709548616, 41)
    scope s2 := sys.io.Scope() {
        for _ in 0..8 {
            s2.go Inc(sys.io, &c)
        }
    }
    v := c.Load(atomic.SeqCst)
    try sys.Print("count {a} {b}\n", (a: v.lo, b: v.hi))
}
