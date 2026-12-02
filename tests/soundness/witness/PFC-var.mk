// verdict: reject E0608
// note: a var bound to a module-private function and assigned again: the call through f no longer names one item, so it is judged by f's type, the function's own fn type, which declares no flow; Second returns b, so keep would hold y past its scope. The initial value and the assigned one are each a conversion judged against Second's inferred flows
Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    var f := Second // <- E0608
    if Cond() {
        f = Second // <- E0608
    }
    if Cond() {
        y: i32 = 2
        keep = f(&x, &y)
    }
    return *keep
}
