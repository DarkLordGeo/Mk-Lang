// verdict: reject E0505
// note: a body reads through a reference into the sub-struct q.inner (self.inner) of its own parameter: a shared reborrow (&q.inner), a result held from a callee that returns &q.inner (Sub), a reference kept in a local struct (Holder). ri.r is Inner's field r there, so the result is what q.inner holds (the loan on y). Tagged with the path at Outer's level it was B(1, [0]), o.a's loan on x. Accepted, keep reads y's dead slot
struct Inner {
    r: &i32
}

struct Outer {
    a: &i32
    inner: Inner
}

struct Holder {
    ri: &Inner
}

Sub(o: &Outer): &Inner {
    return &o.inner
}

Reborrow(q: &Outer): &i32 {
    ri := &q.inner
    return ri.r
}

Summary(q: &Outer): &i32 {
    si := Sub(q)
    return si.r
}

Outer.Reborrow(&self): &i32 {
    ri := &self.inner
    return ri.r
}

Held(q: &Outer): &i32 {
    h := Holder(ri: &q.inner)
    return h.ri.r
}

Func() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Reborrow(&o) // <- E0505
    }
    Use(keep)
}

ThroughSummary() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Summary(&o) // <- E0505
    }
    Use(keep)
}

Method() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = o.Reborrow() // <- E0505
    }
    Use(keep)
}

ThroughHolder() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Held(&o) // <- E0505
    }
    Use(keep)
}
