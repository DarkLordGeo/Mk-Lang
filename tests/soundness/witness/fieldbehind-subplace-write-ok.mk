// verdict: ok
// note: twin of fieldbehind-subplace-write with writes into o's own field a through a reference to the whole of o: the parameter itself, a result held from a callee that returns its argument (SelfOf), a receiver; and writes into o.inner through an argument that points at it (SetR(mut o.inner, v), forwarded). The reference's referent is the parameter's own type, so q.a is B(1, [0]), o.a alone, and o.inner.r still holds the loan on t; the loan on y in o.inner leaves o.a alone. Rejected if every write through a loan of all of the parameter lands in all of it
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

SetR(i: mut Inner, v: &T) {
    i.r = v
}

SelfOf(q: mut Outer): mut Outer {
    return q
}

SetA(q: mut Outer, v: &i32) {
    q.a = v
}

SetAViaResult(q: mut Outer, v: &i32) {
    rq := SelfOf(q)
    rq.a = v
}

Outer.SetA(mut self, v: &i32) {
    self.a = v
}

Forward(q: mut Outer, v: &T) {
    SetR(mut q.inner, v)
}

WholeArg() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y: i32 = 2
        SetA(mut o, &y)
        Use(o.a)
    }
    keep := o.inner.r
    Use(keep)
}

WholeViaResult() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y: i32 = 2
        SetAViaResult(mut o, &y)
        Use(o.a)
    }
    keep := o.inner.r
    Use(keep)
}

WholeMethod() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y: i32 = 2
        o.SetA(&y)
        Use(o.a)
    }
    keep := o.inner.r
    Use(keep)
}

FieldArg() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y := T(v: 2)
        SetR(mut o.inner, &y)
    }
    Use(o.a)
}

Forwarded() {
    x: i32 = 1
    t := T(v: 1)
    var o := Outer(a: &x, inner: Inner(r: &t))
    if Cond() {
        y := T(v: 2)
        Forward(mut o, &y)
    }
    Use(o.a)
}
