// verdict: reject E0505
// note: generic twin of fieldbehind-split-field: Get[T] returns i.r of an Inner[T] borrowed as the field o.inner of a split local, so the result holds the loan on y. Accepted, keep reads y's dead slot
struct Inner[T] {
    r: &T
}

struct Outer[T] {
    a: &T
    inner: Inner[T]
}

Get[T](i: &Inner[T]): &T {
    return i.r
}

Caller() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer[i32](a: &x, inner: Inner[i32](r: &y))
        keep = Get(&o.inner) // <- E0505
    }
    Use(keep)
}
