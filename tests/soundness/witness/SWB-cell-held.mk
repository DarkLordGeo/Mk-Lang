// verdict: reject E0505
// note: s holds two Cells; h := &s is a shared whole borrow of a type with Cells inline, which makes s whole, and s stays whole while field stores reach it: the store of &short into s.c goes to every field. Shift(h) moves c's loan into d through h; reading s.d after short's block is E0505. If s stayed split, d would not hold short and the read would reach a dead local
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
