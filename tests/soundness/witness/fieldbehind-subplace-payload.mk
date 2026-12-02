// verdict: reject E0505
// note: a reference into the sub-struct inner of a split ?Outer local's payload holds the loan of all of mo: &o.inner of a payload reference o read in the body (ri.r) and passed to Get. Inner is neither ?Outer nor its payload Outer, so ri.r is Inner's field r, never mo's field 0 (o.a, the loan on x). Accepted, keep reads y's dead slot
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
