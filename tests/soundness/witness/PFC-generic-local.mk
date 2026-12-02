// verdict: reject E0608
// note: a local bound to an instance of a generic module-private function: the call through f is judged by f's type, the instance's own fn type, which declares no flow; SecondOf returns b, so keep would hold y past its scope. The binding is a conversion judged against the instance's inferred flows
SecondOf[T](a: &T, b: &T): &T {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    f := SecondOf[i32] // <- E0608
    if Cond() {
        y: i32 = 2
        keep = f(&x, &y)
    }
    return *keep
}
