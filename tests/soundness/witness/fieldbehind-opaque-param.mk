// verdict: reject E0505
// Why: a type parameter is opaque to the self-reach walk: a generic body's reading serves every instance, one that reaches itself among them.
// What: Read[T] reads r.a of r := f(p) with p: &Pair[T]; at Pair[?&L], Down returns the Pair inside the L that p.rest points at, whose a holds the loan on y.
// How: Pair[T] reaches itself for some T, so f(p) holds p's inner loan beside its loan of the referent, and Read's result is B(1, *) as well as B(1, [a]): keep holds g's loan. With a type parameter taken to reach nothing the result was B(1, [a]), mh's field a, the loan on x.
struct Pair[T] {
    a: &i32
    b: &i32
    rest: T
}

struct L {
    v: Pair[?&L]
}

Read[T](p: &Pair[T], f: fn(&Pair[T]): &Pair[T]): &i32 {
    r := f(p)
    return r.a
}

Down(p: &Pair[?&L]): &Pair[?&L] {
    return match p.rest {
        some(l) { &l.v }
        none { p }
    }
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := L(v: Pair[?&L](a: &y, b: &y, rest: none))
        mh := Pair[?&L](a: &x, b: &x, rest: some(&g))
        keep = Read(&mh, Down) // <- E0505
    }
    Use(keep)
}
