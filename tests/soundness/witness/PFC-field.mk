// verdict: reject E0608
// note: a struct field of a fn type that declares no store, given a module-private function that stores v into *dst: a call through h.g stores nothing, so keep would hold y past its scope. The field value is a conversion judged against Store's inferred flows
struct Holder {
    g: fn(dst: mut &i32, v: &i32)
}

Store(dst: mut &i32, v: &i32) {
    *dst = v
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    h := Holder(g: Store) // <- E0608
    if Cond() {
        y: i32 = 2
        h.g(mut keep, &y)
    }
    return *keep
}
