// verdict: reject E0505
// note: while h := &s lives, a store into s.c reaches every field that can receive c's loans; g, a &i32, can receive the &i32 inside c's ?&i32, so g holds short's loan and reading *s.g after short's block is E0505
struct S {
    c: Cell[?&i32]
    g: &i32
}

Look(s: &S): bool {
    return s.c.Load().IsNone()
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    s := S(c: Cell[?&i32].New(none), g: &k)
    h := &s
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short)) // <- E0505
        _ = Look(h)
        s.c.Store(none)
    }
    v := *s.g
    try sys.Print("{v}\n", (v))
}
