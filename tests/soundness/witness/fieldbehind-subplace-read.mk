// verdict: reject E0505
// note: a read in the body through a reference that points into o.inner while its loan borrows the split local o whole: a result held from a callee that returns &o.inner (Sub, SubM), a shared reborrow through a reference to o (&ro.inner, &ro.mid.inner). si.r is Inner's field r there, never o's field 0 (o.a or o.b, the loan on x). Accepted, keep reads y's dead slot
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

Sub(o: &Outer): &Inner {
    return &o.inner
}

Outer.SubM(&self): &Inner {
    return &self.inner
}

Summary() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        si := Sub(&o)
        keep = si.r // <- E0505
    }
    Use(keep)
}

Method() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        si := o.SubM()
        keep = si.r // <- E0505
    }
    Use(keep)
}

Reborrow() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer(a: &x, inner: Inner(r: &y))
        ro := &o
        ri := &ro.inner
        keep = ri.r // <- E0505
    }
    Use(keep)
}

TwoLevels() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        o := Outer2(b: &x, mid: Outer(a: &x, inner: Inner(r: &y)))
        ro := &o
        ri := &ro.mid.inner
        keep = ri.r // <- E0505
    }
    Use(keep)
}
