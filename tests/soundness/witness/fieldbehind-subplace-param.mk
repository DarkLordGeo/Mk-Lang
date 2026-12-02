// verdict: reject E0505
// note: Mid passes a reference to the sub-struct o.inner (or self.inner, o.mid.inner) of its own parameter, so Get's B(1, [0]) names Inner's field r, never Outer's field a: Mid's result holds what the inner sub-struct holds (the loan on y). Re-tagged at Outer's level, it held only o.a's loan on x. Accepted, keep reads y's dead slot
struct Inner {
    r: &i32
}

struct Outer {
    a: &i32
    inner: Inner
}

struct Outer2 {
    b: &i32
    mid: Outer
}

Get(i: &Inner): &i32 {
    return i.r
}

Inner.Read(&self): &i32 {
    return self.r
}

Mid(o: &Outer): &i32 {
    return Get(&o.inner)
}

Outer.Mid(&self): &i32 {
    return self.inner.Read()
}

Mid2(o: &Outer2): &i32 {
    return Get(&o.mid.inner)
}

MidRef(o: &Outer): &i32 {
    ri := &o.inner
    return Get(ri)
}

Func() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = Mid(&o) // <- E0505
    }
    Use(keep)
}

Method() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = o.Mid() // <- E0505
    }
    Use(keep)
}

TwoLevels() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer2(b: &x, mid: Outer(a: &x, inner: Inner(r: &y)))
        keep = Mid2(&o) // <- E0505
    }
    Use(keep)
}

ThroughLocal() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        keep = MidRef(&o) // <- E0505
    }
    Use(keep)
}
