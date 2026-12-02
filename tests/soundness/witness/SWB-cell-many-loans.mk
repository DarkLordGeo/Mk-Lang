// verdict: reject E0505
// note: as SWB-cell-held.mk with many earlier borrows of s's fields and of s whole, each ended: the live h is still found among them
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

S.Has(&self): bool {
    return !self.d.Load().IsNone()
}

Shift(s: &S) {
    s.d.Store(s.c.Load())
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(none))
    var n := 0
    if s.c.Load().IsNone() {
        n += 1
    }
    if s.d.Load().IsNone() {
        n += 1
    }
    if s.Has() {
        n += 1
    }
    if s.c.Load().IsNone() {
        n += 1
    }
    if s.Has() {
        n += 1
    }
    if s.d.Load().IsNone() {
        n += 1
    }
    if s.Has() {
        n += 1
    }
    if s.c.Load().IsNone() {
        n += 1
    }
    if s.Has() {
        n += 1
    }
    h := &s
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short)) // <- E0505
        Shift(h)
        s.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v} {n}\n", (v, n))
    }
}
