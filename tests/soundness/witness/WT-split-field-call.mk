// verdict: reject E0505
// note: `PutR(x: &i32 into s.r, s: mut Sub)` called as `PutR(&short, GetSub(mut o))` on a split local o: the call result points at o.sub and carries the loan of all of o. The path's step r indexes Sub, not Outer, so the store lands in o.sub (field 1), and Use(o.sub.r) after short's scope is E0505 at `&short`. Reading step r (index 0) against Outer names o.a: accepted, short is read after its scope
struct Sub {
    r: &i32
}

struct Outer {
    a: &i32
    sub: Sub
}

PutR(x: &i32 into s.r, s: mut Sub) {
    s.r = x
}

GetSub(o: mut Outer): mut Sub {
    return mut o.sub
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, sub: Sub(r: &x0))
    if Cond() {
        short: i32 = 2
        PutR(&short, GetSub(mut o)) // <- E0505
    }
    Use(o.sub.r)
}
