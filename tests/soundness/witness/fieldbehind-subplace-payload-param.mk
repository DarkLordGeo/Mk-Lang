// verdict: reject E0505
// note: a body reads through a reference into the sub-struct inner of the payload of its &?Outer parameter (ri := &o.inner in the some(o) arm). Inner is neither ?Outer nor its payload Outer, so q's inner loan stays untagged and the result is what all of q holds (the loan on y). Tagged with the path at Outer's level it was B(1, [0]), mo's field a, the loan on x. Accepted, keep reads y's dead slot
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
