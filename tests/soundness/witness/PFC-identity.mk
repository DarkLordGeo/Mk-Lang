// verdict: reject E0608
// note: a module-private function passed through a generic identity: T becomes the function's own fn type, which declares no flow, so the call through f holds no loan on its arguments; Second returns b, so keep would hold y past its scope. The argument is a conversion judged against Second's inferred flows
Second(a: &i32, b: &i32): &i32 {
    return b
}

Id[T](v: T): T {
    return v
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    f := Id(Second) // <- E0608
    if Cond() {
        y: i32 = 2
        keep = f(&x, &y)
    }
    return *keep
}
