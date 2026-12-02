// verdict: ok
// Why: a concrete instance whose type does not reach itself keeps the narrowed read.
// What: Read reads r.a of r := f(p) at Pair[i32], f is Same; mh.b holds the loan on y, which ends first.
// How: Pair[i32] reaches no Pair, so f(p) points at the referent itself and r.a is mh's field a: keep holds the loan on x alone, and the program is accepted.
struct Pair[T] {
    a: &i32
    b: &i32
    rest: T
}

Read(p: &Pair[i32], f: fn(&Pair[i32]): &Pair[i32]): &i32 {
    r := f(p)
    return r.a
}

Same(p: &Pair[i32]): &Pair[i32] {
    return p
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh := Pair[i32](a: &x, b: &y, rest: 0)
        keep = Read(&mh, Same)
    }
    Use(keep)
}
