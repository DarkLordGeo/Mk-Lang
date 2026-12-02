// verdict: reject E0505
// note: the argument points into o.inner while its loan borrows the split local o whole: a shared reborrow through a reference to o (&ro.inner), a result held from the argument of a callee that returns &o.inner (Sub). Get's B(1, [0]) is Inner's field r there, never o's field 0 (o.a, the loan on x). Accepted, keep reads y's dead slot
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

Sub(o: &Outer): &Inner {
    return &o.inner
}

Reborrow() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        ro := &o
        keep = Get(&ro.inner) // <- E0505
    }
    Use(keep)
}

Summary() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Get(Sub(&o)) // <- E0505
    }
    Use(keep)
}

SummaryLocal() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        si := Sub(&o)
        keep = Get(si) // <- E0505
    }
    Use(keep)
}

ReborrowLocal() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        ro := &o
        ri := &ro.inner
        keep = Get(ri) // <- E0505
    }
    Use(keep)
}
