// verdict: reject E0608
// note: a local bound to a module-private function whose flows are inferred, converted to an alias of its own fn type: the alias declares no flow, so a call through fs[0] stores nothing into keep; Store stores v into dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

type S = fn(dst: mut &i32, v: &i32)

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    f := Store
    fs := [S(f)] // <- E0608
    if Cond() {
        y: i32 = 2
        fs[0](mut keep, &y)
    }
    return *keep
}
