// verdict: reject E0608
// note: a module-private function whose flows are inferred, stored in a record field. The field's type is the function's own fn type, which declares no flow, so a call through t.f holds no loan on its arguments; Second returns b, so keep would hold y past its scope
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    t := (f: Second, n: 1) // <- E0608
    if c {
        y: i32 = 2
        keep = t.f(&x, &y)
    }
    return *keep
}
