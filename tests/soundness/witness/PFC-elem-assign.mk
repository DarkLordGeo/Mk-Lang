// verdict: reject E0608
// note: a module-private function whose flows are inferred, an element of a var array and then assigned to an element of it. The element type declares no flow, so a call through fs[0] holds no loan on y; Second returns b, so keep would hold y past its scope. Each place the function becomes an element is judged
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(c: bool): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    var fs := [Second] // <- E0608
    fs[0] = Second     // <- E0608
    if c {
        y: i32 = 2
        keep = fs[0](&x, &y)
    }
    return *keep
}
