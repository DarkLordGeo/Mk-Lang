// verdict: reject E0608
// note: an assignment to a struct field of a fn type that declares no store, of a module-private function that stores v into *dst: a call through h.g stores nothing, so keep would hold y past its scope. The assigned value is a conversion judged against Store's inferred flows
struct Holder {
    g: fn(dst: mut &i32, v: &i32)
}

Store(dst: mut &i32, v: &i32) {
    *dst = v
}

Skip(dst: mut &i32, v: &i32) {
    UseMut(dst)
    Use(v)
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    var h := Holder(g: Skip)
    h.g = Store // <- E0608
    if Cond() {
        y: i32 = 2
        h.g(mut keep, &y)
    }
    return *keep
}
