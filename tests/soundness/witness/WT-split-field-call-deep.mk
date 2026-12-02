// verdict: reject E0505
// note: a second path step through a field reference that a call returned: h.p points at o.sub (GetSub's result) and carries the loan of all of o, so PutR's store into h.p.r lands in o.sub. Use(o.sub.r) after short's scope is E0505 at `&short`. Reading step r (index 0 of Sub) against Outer names o.a: accepted
struct Sub {
    r: &i32
}

struct Outer {
    a: &i32
    sub: Sub
}

struct Holder {
    p: mut Sub
}

PutR(x: &i32 into h.p.r, h: mut Holder) {
    h.p.r = x
}

GetSub(o: mut Outer): mut Sub {
    return mut o.sub
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, sub: Sub(r: &x0))
    if Cond() {
        short: i32 = 2
        var h := Holder(p: GetSub(mut o))
        PutR(&short, mut h) // <- E0505
    }
    Use(o.sub.r)
}
