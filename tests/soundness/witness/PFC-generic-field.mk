// verdict: reject E0608
// note: a module-private function whose flows are inferred, the field of a generic struct whose parameter becomes the function's own fn type. That type declares no flow, so a call through b.v stores nothing into keep; Store stores v into dst, so keep would hold y past its scope
Store(dst: mut &i32, v: &i32) {
    *dst = v
}

struct Box[T] {
    v: T
}

Run(): i32 {
    x: i32 = 1
    var keep: &i32 = &x
    b := Box(v: Store) // <- E0608
    if Cond() {
        y: i32 = 2
        b.v(mut keep, &y)
    }
    return *keep
}
