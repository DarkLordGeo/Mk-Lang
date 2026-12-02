// verdict: reject E0608
// note: a conversion of a module-private function whose flows are inferred, called at once: the call is judged by the alias's type, which declares no flow, so it stores nothing into keep; Store stores v into dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

type S = fn(dst: mut &i32, v: &i32)

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    if Cond() {
        y: i32 = 2
        S(Store)(mut keep, &y) // <- E0608
    }
    return *keep
}
