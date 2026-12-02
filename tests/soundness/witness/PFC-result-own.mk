// verdict: reject E0608
// note: a module-private function whose flows are inferred, returned as a value of its own fn type. The result type declares no flow, so a call through Get() stores nothing into keep; Store stores v into dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

Get(): fn(dst: mut &i32, v: &i32) {
    return Store // <- E0608
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    if Cond() {
        y: i32 = 2
        Get()(mut keep, &y)
    }
    return *keep
}
