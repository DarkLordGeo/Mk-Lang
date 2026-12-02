// verdict: reject E0505
// note: as SWB-cell-held.mk with a record holding the Cells
Shift(s: &(c: Cell[?&i32], d: Cell[?&i32])) {
    s.d.Store(s.c.Load())
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := (c: Cell[?&i32].New(none), d: Cell[?&i32].New(none))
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
