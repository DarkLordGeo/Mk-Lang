// verdict: ok
// note: twin of fieldbehind-split-field with the short-lived loan in o.a: Get(&o.inner) returns what o.inner holds, the loan on x, so y may end first. Rejected, the field the argument borrows is read as o's field 0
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
        o := Outer(a: &y, inner: Inner(r: &x))
        keep = Get(&o.inner)
    }
    Use(keep)
}
