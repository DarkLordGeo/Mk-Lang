// verdict: ok
// note: while h := &s lives, a store into s.c reaches only the fields that can receive c's loans; g, a &bool, is store-disjoint from c's ?&i32, so short stored into c may end while *s.g is read
struct S {
    c: Cell[?&i32]
    g: &bool
}

Look(s: &S): bool {
    return *s.g
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    t: bool = true
    s := S(c: Cell[?&i32].New(none), g: &t)
    h := &s
    if k > 0 {
        short: i32 = 7
        s.c.Store(some(&short))
        _ = Look(h)
        s.c.Store(none)
    }
    v := *s.g
    try sys.Print("{v}\n", (v))
}
