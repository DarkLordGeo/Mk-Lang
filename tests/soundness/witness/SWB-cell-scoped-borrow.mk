// verdict: ok
// note: as SWB-cell-dead-borrow.mk with the whole borrow h held in a block that ends before the store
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
    if k > 0 {
        h := &s
        if !h.Has() {
            return
        }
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
