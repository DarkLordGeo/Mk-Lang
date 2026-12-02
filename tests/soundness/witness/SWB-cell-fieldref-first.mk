// verdict: reject E0505
// note: as SWB-cell-held.mk with the field borrow &s.c taken before the whole borrow h: the store through pc after h still reaches every field of s
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

Shift(s: &S) {
    s.d.Store(s.c.Load())
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(none))
    pc := &s.c
    h := &s
    if k > 0 {
        short: i32 = 7
        pc.Store(some(&short)) // <- E0505
        Shift(h)
        s.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v}\n", (v))
    }
}
