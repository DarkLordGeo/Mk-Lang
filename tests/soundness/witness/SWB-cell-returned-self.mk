// verdict: reject E0505
// note: as SWB-cell-held.mk with the whole borrow of s reaching h through a method that returns self: h holds a whole loan of s, so the store of &short into s.c reaches s.d too
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

S.Me(&self): &S {
    return self
}

Shift(s: &S) {
    s.d.Store(s.c.Load())
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(none))
    h := s.Me()
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short)) // <- E0505
        Shift(h)
        s.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v}\n", (v))
    }
}
