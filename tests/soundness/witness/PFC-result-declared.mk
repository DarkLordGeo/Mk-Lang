// verdict: reject E0505
// note: a module-private function whose flows are inferred, returned as the result of a fn type that declares its real flow from b: the call through Get()'s result holds a loan on y, so keep outlives y
Second(a: &i32, b: &i32): &i32 {
    return b
}

Get(): fn(a: &i32, b: &i32): &i32 from b {
    return Second
}

Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    if c {
        y: i32 = 2
        keep = Get()(&x, &y) // <- E0505
    }
    return *keep
}
