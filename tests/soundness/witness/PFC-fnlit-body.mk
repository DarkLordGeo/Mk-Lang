// verdict: reject E0608
// note: an array literal of a module-private function whose flows are inferred, inside the body of a fn literal, which is a unit of its own. The element type declares no flow, so a call through fs[0] holds no loan on y; Second returns b, so keep would hold y past its scope
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(): i32 {
    h := fn(c: bool): i32 {
        z: i32 = 1
        var keep: &i32 = &z
        fs := [Second] // <- E0608
        if c {
            y: i32 = 2
            keep = fs[0](&z, &y)
        }
        return *keep
    }
    return h(true)
}
