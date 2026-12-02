// verdict: reject E0608
// note: a local bound to a module-private function and read by a fn literal: inside the literal, f is a capture whose call is judged by its type, the function's own fn type, which declares no flow, so the literal fits `from a`; Second returns b, so Each's result would hold y past its scope. The capture is a conversion judged against Second's inferred flows, reported at the binding
Second(a: &i32, b: &i32): &i32 {
    return b
}

Each(n: &i32, m: &i32, const g: fn(a: &i32, b: &i32): &i32 from a): &i32 from n {
    return g(n, m)
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    f := Second // <- E0608
    if Cond() {
        y: i32 = 2
        keep = Each(&x, &y, fn(a: &i32, b: &i32): &i32 {
            return f(a, b)
        })
    }
    return *keep
}
