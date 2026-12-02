// verdict: ok
// note: a struct with Cells inline that is never borrowed whole keeps its fields apart: short, stored into s.c only, may end while s.d is read
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(some(&k)))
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
