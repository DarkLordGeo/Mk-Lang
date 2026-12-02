// verdict: ok
// note: as SWB-cell-dead-borrow.mk with the whole borrow passed to a free function: the argument's borrow ends with the call
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

Look(s: &S): bool {
    return !s.d.Load().IsNone()
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(some(&k)))
    _ = Look(&s)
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
