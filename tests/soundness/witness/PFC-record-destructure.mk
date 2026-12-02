// verdict: reject E0608
// note: a module-private function whose flows are inferred, taken out of a record by destructuring. The local f has the function's own fn type, which declares no flow, so a call through it holds no loan on y; Second returns b, so keep would hold y past its scope
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    n: i32 = 1
    (f, m) := (f: Second, m: n) // <- E0608
    if c {
        y: i32 = 2
        keep = f(&x, &y)
    }
    return *keep + m
}
