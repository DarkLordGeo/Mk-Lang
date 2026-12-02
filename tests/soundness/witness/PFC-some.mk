// verdict: reject E0608
// note: some(..) of a module-private function whose flows are inferred: the optional holds the function's own fn type, which declares no store, so a call through g stores nothing; Store writes v into *dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    o := some(Store) // <- E0608
    if Cond() {
        y: i32 = 2
        if g := o {
            g(mut keep, &y)
        }
    }
    return *keep
}
