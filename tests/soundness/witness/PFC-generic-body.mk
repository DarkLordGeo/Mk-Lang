// verdict: reject E0608
// note: an array literal of a module-private function whose flows are inferred, inside a generic function, checked once for every instance. The element type declares no flow, so a call through fs[0] holds no loan on y; Second returns b, so keep would hold y past its scope
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run[T](c: bool, v: &T): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    fs := [Second] // <- E0608
    if c {
        y: i32 = 2
        keep = fs[0](&x, &y)
    }
    return *keep
}

Outer(c: bool): i32 {
    n: u8 = 1
    return Run[u8](c, &n)
}
