// verdict: reject E0505
// note: the argument borrows the field o.inner of a split local, and Get returns i.r, a path origin B(1, [0]) of Inner. The path is read inside o.inner, so the result holds what o.inner holds (the loan on y), never o's own field 0 (o.a, the loan on x). Accepted, keep reads y's dead slot
struct Inner {
    r: &i32
}

struct Outer {
    a: &i32
    inner: Inner
}

Get(i: &Inner): &i32 {
    return i.r
}

Caller() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Get(&o.inner) // <- E0505
    }
    Use(keep)
}
