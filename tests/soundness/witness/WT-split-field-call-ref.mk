// verdict: reject E0505
// note: GetP returns `mut *o.p`, what o.p points at (t), so PutR's store of short lands in t. Use(t.r) after short's scope is E0505 at `&short`, though o.sub, the one Sub inline in Outer, is not where it lands
struct Sub {
    r: &i32
}

struct Outer {
    a: &i32
    sub: Sub
    p: mut Sub
}

PutR(x: &i32 into s.r, s: mut Sub) {
    s.r = x
}

GetP(o: mut Outer): mut Sub {
    return mut *o.p
}

Caller() {
    x0: i32 = 1
    var t := Sub(r: &x0)
    if Cond() {
        short: i32 = 2
        var o := Outer(a: &x0, sub: Sub(r: &x0), p: mut t)
        PutR(&short, GetP(mut o)) // <- E0505
    }
    Use(t.r)
}
