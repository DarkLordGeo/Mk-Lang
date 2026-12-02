// verdict: reject E0608
// note: a module-private function passed where a parameter's fn type declares no store: Apply's body calls g by its type and stores nothing, so Apply's own inferred flows store nothing either; Store writes v into *dst, so keep would hold y past its scope. The argument is a conversion judged against Store's inferred flows
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

Apply(g: fn(dst: mut &i32, v: &i32), dst: mut &i32, v: &i32) {
    g(dst, v)
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    if Cond() {
        y: i32 = 2
        Apply(Store, mut keep, &y) // <- E0608
    }
    return *keep
}
