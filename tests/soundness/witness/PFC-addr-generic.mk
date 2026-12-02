// verdict: reject E0608
// note: an instance of a generic module-private function whose flows are inferred, read back through a reference to it: g's type is the instance's own fn type, which declares no flow, so the call through g holds no loan on its arguments; SecondOf returns b, so keep would hold y past its scope
SecondOf[T](a: &T, b: &T): &T {
    return b
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    g := *&SecondOf[i32] // <- E0608
    if Cond() {
        y: i32 = 2
        keep = g(&x, &y)
    }
    return *keep
}
