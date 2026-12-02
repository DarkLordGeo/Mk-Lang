// verdict: reject E0608
// note: a module-private function whose flows are inferred, the initial value of a global whose fn type declares the flow from a. Second returns b, so a call through G would let keep hold y past its scope
Second(a: &i32, b: &i32): &i32 {
    return b
}

var G: fn(a: &i32, b: &i32): &i32 from a = Second // <- E0608

Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    if c {
        y: i32 = 2
        keep = G(&x, &y)
    }
    return *keep
}
