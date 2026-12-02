// verdict: ok
// note: twin of the fieldbehind-subplace witnesses with the short-lived loan in o.inner and a path into o's own field a: the argument points at the whole of o (&o, a local reference to o, a forwarded parameter, a receiver), so A's B(1, [0]) is o.a, the loan on x, and y may end first. Rejected if the argument's loan is read at the path's level only for a direct borrow
struct Inner {
    r: &i32
}

struct Outer {
    a: &i32
    inner: Inner
}

A(o: &Outer): &i32 {
    return o.a
}

Outer.A(&self): &i32 {
    return self.a
}

Fwd(o: &Outer): &i32 {
    return A(o)
}

Outer.Fwd(&self): &i32 {
    return self.A()
}

Direct() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = A(&o)
    }
    Use(keep)
}

ThroughLocal() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        ro := &o
        keep = A(ro)
    }
    Use(keep)
}

Forwarded() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Fwd(&o)
    }
    Use(keep)
}

Receiver() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = o.Fwd()
    }
    Use(keep)
}
