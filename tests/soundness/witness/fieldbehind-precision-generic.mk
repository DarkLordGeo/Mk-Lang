// verdict: reject E0505
// Why: a sound program the level rule rejects: a generic body reads a field through a call's result whole, since its type names a type parameter.
// What: FirstOf reads q.a of q := IdR(p), which is p itself, so the result is pr.a, the loan on x; pr.b holds the loan on y, and y ends first.
// How: Pair[T] names T, which may be a type that holds a Pair[T], so IdR(p) holds p's inner loan beside its loan of the referent and q.a reads what lies behind p: the caller's result holds pr's whole loan. Precision only: memory.md lists the rewrite (X18).
struct Pair[T] {
    a: &T
    b: &T
}

IdR[T](x: &T): &T {
    return x
}

FirstOf[T](p: &Pair[T]): &T {
    q := IdR(p)
    return q.a
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        pr := Pair[i32](a: &x, b: &y)
        keep = FirstOf(&pr) // <- E0505
    }
    Use(keep)
}