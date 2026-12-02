// verdict: reject E0608
// note: an array literal of module-private functions whose flows are inferred. The element type is the functions' own fn type, which declares no flow, so a call through fs[0] holds no loan on its arguments; Second returns b, so keep would hold y past its scope. Each element is a conversion to the array's fn type and is judged against Second's inferred flows
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    fs := [Second] // <- E0608
    if Cond() {
        y: i32 = 2
        keep = fs[0](&x, &y)
    }
    return *keep
}
