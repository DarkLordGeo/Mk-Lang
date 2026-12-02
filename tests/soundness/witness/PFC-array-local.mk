// verdict: reject E0608
// note: a local bound to a module-private function is called by its item, but stored in an array it is a value of the function's own fn type, which declares no flow; Second returns b, so keep would hold y past its scope. The read of f into the array is a conversion judged against Second's inferred flows
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    f := Second
    fs := [f] // <- E0608
    if Cond() {
        y: i32 = 2
        keep = fs[0](&x, &y)
    }
    return *keep
}
