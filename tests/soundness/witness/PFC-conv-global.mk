// verdict: reject E0608
// note: a conversion of a module-private function whose flows are inferred, the initial value of a global: the alias declares no flow, so a call through G[0] stores nothing into keep; Store stores v into dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

type S = fn(dst: mut &i32, v: &i32)

var G: [1]S = [S(Store)] // <- E0608

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    if Cond() {
        y: i32 = 2
        G[0](mut keep, &y)
    }
    return *keep
}
