// verdict: reject E0608
// note: a binding typed with a fn type that declares no store, given a module-private function that stores v into *dst: the type is the function's own, so no conversion was judged, though a call through any copy of g would store nothing. The binding is a conversion judged against Store's inferred flows
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    g: fn(dst: mut &i32, v: &i32) = Store // <- E0608
    h := [g]
    if Cond() {
        y: i32 = 2
        h[0](mut keep, &y)
    }
    return *keep
}
