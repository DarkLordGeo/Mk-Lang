// verdict: reject E0608
// note: a local bound to a module-private function is called by its item, but a reference to it hands the value on: g, copied out through r, is a value of the function's own fn type, which declares no flow, so the call through g holds no loan on its arguments; Second returns b, so keep would hold y past its scope. The read of f under `&` is a conversion judged against Second's inferred flows
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    f := Second
    r := &f // <- E0608
    g := *r
    if Cond() {
        y: i32 = 2
        keep = g(&x, &y)
    }
    return *keep
}
