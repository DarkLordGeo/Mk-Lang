// verdict: reject E0608
// note: a conversion of a module-private function whose flows are inferred, inside some(..): the optional's fn type declares no flow, so the call through h stores nothing into keep; Store stores v into dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

type S = fn(dst: mut &i32, v: &i32)

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    o := some(S(Store)) // <- E0608
    if h := o {
        if Cond() {
            y: i32 = 2
            h(mut keep, &y)
        }
    }
    return *keep
}
