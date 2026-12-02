// verdict: reject E0505
// note: as SWB-cell-held.mk with Shift a method called on h
struct S {
    c: Cell[?&i32]
    d: Cell[?&i32]
}

S.Shift(&self) {
    self.d.Store(self.c.Load())
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), d: Cell[?&i32].New(none))
    h := &s
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short)) // <- E0505
        h.Shift()
        s.c.Store(none)
    }
    if r := s.d.Load() {
        v := *r
        try sys.Print("{v}\n", (v))
    }
}
