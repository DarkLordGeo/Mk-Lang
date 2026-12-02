// verdict: reject E0608
// note: the arms of a match that yield module-private functions: the value takes the functions' own fn type, which declares no flow; First returns a and Second returns b, so keep would hold y past its scope. Each arm is a conversion judged against its function's inferred flows
First(a: &i32, b: &i32): &i32 {
    return a
}

Second(a: &i32, b: &i32): &i32 {
    return b
}

Run(n: int): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    f := match n {
        0 {
            First // <- E0608
        }
        _ {
            Second // <- E0608
        }
    }
    if Cond() {
        y: i32 = 2
        keep = f(&x, &y)
    }
    return *keep
}
