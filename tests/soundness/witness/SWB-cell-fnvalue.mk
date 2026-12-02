// verdict: reject E0505
// note: as SWB-cell-held.mk with Shift called through a fn value, so no body is judged at the call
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
    h := &s
    f: fn(&S) = Shift
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short)) // <- E0505
        f(h)
        s.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v}\n", (v))
    }
}
