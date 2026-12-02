// verdict: reject E0504
// note: a shared reference to s made through an exclusive borrow (S.Me(mut self)) keeps that exclusive loan live, so a store into s.c while h lives is E0504 before any field set is consulted
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

S.Me(mut self): &S {
    return &*self
}

Shift(s: &S) {
    s.d.Store(s.c.Load())
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    var s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(none))
    h := s.Me()
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short)) // <- E0504
        Shift(h)
        s.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v}\n", (v))
    }
}
