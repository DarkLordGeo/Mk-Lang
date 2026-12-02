// verdict: reject E0505
// Why: a reference into a sub-struct of a split ?Outer local's payload holds the loan of all of mo, so a field read through it is not read at mo's level.
// What: ri := &o.inner in a some(o) arm of a match on &mo, read in the body (ri.r) and passed to Get, holds the loan on y that o.inner holds.
// How: Inner is neither ?Outer nor its payload Outer, so mo's loan is read whole. Read at mo's level, ri.r is mo's field 0 (o.a, the loan on x), and keep reads y's dead slot.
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

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mo: ?Outer = some(Outer(a: &x, inner: Inner(r: &y)))
        rm := &mo
        match rm {
            some(o) {
                ri := &o.inner
                keep = ri.r // <- E0505
            }
            none {}
        }
    }
    Use(keep)
}

CallSite() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mo: ?Outer = some(Outer(a: &x, inner: Inner(r: &y)))
        rm := &mo
        match rm {
            some(o) { keep = Get(&o.inner) } // <- E0505
            none {}
        }
    }
    Use(keep)
}
