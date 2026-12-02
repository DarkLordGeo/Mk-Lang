// verdict: reject E0505
// note: as SWB-cell-held.mk with the source Cell inside a nested struct, one field of s: the store into s.inner.c reaches every field once &s has made s whole
struct In {
    c: Cell[?&i32]
}

struct S {
    inner: In
    d: Cell[?&i32]
}

Shift(s: &S) {
    s.d.Store(s.inner.c.Load())
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(inner: In(c: Cell[?&i32].New(none)), d: Cell[?&i32].New(none))
    h := &s
    if k > 0 {
        short: i32 = 7
        s.inner.c.Store(some(&short)) // <- E0505
        Shift(h)
        s.inner.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v}\n", (v))
    }
}
