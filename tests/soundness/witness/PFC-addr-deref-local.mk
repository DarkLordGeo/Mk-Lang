// verdict: reject E0608
// note: a module-private function whose flows are inferred, copied out through a reference into a local and then into a var: the call through h is judged by h's type, the function's own fn type, which declares no flow; Second returns b, so keep would hold y past its scope
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    g := *&Second // <- E0608
    var h := g
    if Cond() {
        y: i32 = 2
        keep = h(&x, &y)
    }
    return *keep
}
