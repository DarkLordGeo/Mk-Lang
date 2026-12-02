// verdict: reject E0608
// note: a module-private function whose flows are inferred, returned as the result of a fn type that declares the flow from a. Second returns b, so a call through Get()'s result would let keep hold y past its scope; the return is a conversion judged against Second's inferred flows
Second(a: &i32, b: &i32): &i32 {
    return b
}

Get(): fn(a: &i32, b: &i32): &i32 from a {
    return Second // <- E0608
}

Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    if c {
        y: i32 = 2
        keep = Get()(&x, &y)
    }
    return *keep
}
