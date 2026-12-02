// verdict: ok
// note: twin of fieldbehind-subplace-read and fieldbehind-subplace-body with the short-lived loan in o.inner and a read of o's own field a through a reference to the whole of o: a local reference, a result held from a callee that returns its argument (Self, SelfM), a forwarded parameter, a reference kept in a local struct. The reference's referent is the loaned place's type, so .a is o.a (the loan on x) and y may end first. Rejected if a reference is read at the loaned place's level only when it was taken there
struct Inner {
    r: &i32
}

struct Outer {
    a: &i32
    inner: Inner
}

struct Holder {
    ro: &Outer
}

Self(o: &Outer): &Outer {
    return o
}

Outer.SelfM(&self): &Outer {
    return self
}

Forward(q: &Outer): &i32 {
    rq := q
    return rq.a
}

Summary(q: &Outer): &i32 {
    s := Self(q)
    return s.a
}

Outer.Summary(&self): &i32 {
    s := self.SelfM()
    return s.a
}

Held(q: &Outer): &i32 {
    h := Holder(ro: q)
    return h.ro.a
}

Direct() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        ro := &o
        keep = ro.a
    }
    Use(keep)
}

ThroughSelf() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        so := Self(&o)
        keep = so.a
    }
    Use(keep)
}

ThroughMethod() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        so := o.SelfM()
        keep = so.a
    }
    Use(keep)
}

Params() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Forward(&o)
        keep = Summary(&o)
        keep = o.Summary()
        keep = Held(&o)
    }
    Use(keep)
}
