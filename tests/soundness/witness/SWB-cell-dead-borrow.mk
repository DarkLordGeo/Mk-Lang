// verdict: ok
// note: a statement-scoped &self call borrows s whole only for the call; once no root holds that borrow, a store into s.c lands in c alone, and short may end while s.d is read
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

S.Has(&self): bool {
    return !self.d.Load().IsNone()
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(some(&k)))
    if !s.Has() {
        return
    }
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short))
        s.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v}\n", (v))
    }
}
