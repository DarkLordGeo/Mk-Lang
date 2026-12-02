// verdict: reject E0505
// note: a dead statement-scoped borrow does not hide a later live one: after s.Has() ends, h := &s borrows s whole again and the store of &short into s.c reaches s.d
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
    if s.Has() {
        return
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
        try sys.Print("{v}\n", (v))
    }
}
