// verdict: reject E0505
// note: an exclusive reborrow of the split local o (mut o) passed on as &mo.inner: the argument points into o.inner, so Get's B(1, [0]) is Inner's field r (the loan on y), never o's field 0 (o.a, the loan on x). Accepted, keep reads y's dead slot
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

ThroughMut() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        var o := Outer(a: &x, inner: Inner(r: &y))
        mo := mut o
        keep = Get(&mo.inner) // <- E0505
    }
    Use(keep)
}
