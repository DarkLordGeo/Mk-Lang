// verdict: reject E0608
// note: a module-private function whose flows are inferred, read back through a reference to it and stored in an array. The element type is the function's own fn type, which declares no flow, so a call through fs[0] holds no loan on its arguments; Second returns b, so keep would hold y past its scope. The operand of `&` is a value of that type, judged against Second's inferred flows
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    fs := [*&Second] // <- E0608
    if Cond() {
        y: i32 = 2
        keep = fs[0](&x, &y)
    }
    return *keep
}
