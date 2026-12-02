// verdict: reject E0505
// note: a body writes through a reference into a sub-struct of its own parameter: a mut reborrow (mut q.inner), a result held from a callee that returns mut q.inner (InnerOf), a receiver (mut self.inner), a reference kept in a local struct (Holder), two levels down (mut q.mid.inner). The reference holds the loan of all of q, and ri.r is Inner's field r, a place inside q that loan does not name, so the write lands in all of q and the caller's o holds the loan on y. Recorded at Outer's level it was B(1, [0]), q.a. Accepted, keep reads y's dead slot
struct T {
    v: i32
}

struct Inner {
    r: &T
}

struct Outer {
    a: &i32
    inner: Inner
}

struct Outer2 {
    b: &i32
    mid: Outer
}

struct Holder {
    ri: mut Inner
}

InnerOf(q: mut Outer): mut Inner {
    return mut q.inner
}

SetIR(q: mut Outer, v: &T) {
    ri := mut q.inner
    ri.r = v
}

SetViaResult(q: mut Outer, v: &T) {
    ri := InnerOf(q)
    ri.r = v
}

Outer.SetIR(mut self, v: &T) {
    ri := mut self.inner
    ri.r = v
}

SetViaHolder(q: mut Outer, v: &T) {
    h := Holder(ri: mut q.inner)
    h.ri.r = v
}

SetTwoLevels(q: mut Outer2, v: &T) {
    ri := mut q.mid.inner
    ri.r = v
}

Reborrow() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y := T(v: 2)
        SetIR(mut o, &y) // <- E0505
    }
    keep := o.inner.r
    Use(keep)
}

ViaResult() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y := T(v: 2)
        SetViaResult(mut o, &y) // <- E0505
    }
    keep := o.inner.r
    Use(keep)
}

ViaMethod() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y := T(v: 2)
        o.SetIR(&y) // <- E0505
    }
    keep := o.inner.r
    Use(keep)
}

ViaHolder() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y := T(v: 2)
        SetViaHolder(mut o, &y) // <- E0505
    }
    keep := o.inner.r
    Use(keep)
}

TwoLevels() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer2(b: &x, mid: Outer(a: &x, inner: Inner(r: &t)))
    if Cond() {
        y := T(v: 2)
        SetTwoLevels(mut o, &y) // <- E0505
    }
    keep := o.mid.inner.r
    Use(keep)
}
