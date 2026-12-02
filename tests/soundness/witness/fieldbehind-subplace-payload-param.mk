// verdict: reject E0505
// Why: a body read through a reference into a sub-struct of its &?Outer parameter's payload is not tagged with a path read from the parameter's referent.
// What: ReadR's ri := &o.inner in a some(o) arm returns ri.r, what q.inner holds: the caller's loan on y.
// How: Inner is neither ?Outer nor its payload Outer, so q's inner loan stays untagged and the result is B(1, *). Tagged with the path it was B(1, [0]), mo's field a, the loan on x, and keep reads y's dead slot.
struct Inner {
    r: &i32
}

struct Outer {
    a: &i32
    inner: Inner
}

ReadR(q: &?Outer, d: &i32): &i32 {
    return match q {
        some(o) {
            ri := &o.inner
            ri.r
        }
        none { d }
    }
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mo: ?Outer = some(Outer(a: &x, inner: Inner(r: &y)))
        keep = ReadR(&mo, &x) // <- E0505
    }
    Use(keep)
}
