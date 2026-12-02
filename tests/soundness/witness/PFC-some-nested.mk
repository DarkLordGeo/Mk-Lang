// verdict: reject E0608
// note: a module-private function whose flows are inferred, wrapped in an optional of an optional. The payload's type declares no flow, so a call through the unwrapped value holds no loan on y; Second returns b, so keep would hold y past its scope
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    o := some(some(Second)) // <- E0608
    if a := o {
        if g := a {
            if c {
                y: i32 = 2
                keep = g(&x, &y)
            }
        }
    }
    return *keep
}
