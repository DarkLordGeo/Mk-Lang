// verdict: reject E0608
// note: a local bound to a conversion of a module-private function whose flows are inferred: the call through g is judged by g's type, the alias of the function's own fn type, which declares no flow; Store stores v into dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

type S = fn(dst: mut &i32, v: &i32)

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    g := S(Store) // <- E0608
    if Cond() {
        y: i32 = 2
        g(mut keep, &y)
    }
    return *keep
}
