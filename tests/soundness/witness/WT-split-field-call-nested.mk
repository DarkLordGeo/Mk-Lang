// verdict: reject E0505
// note: as WT-split-field-call with Sub two fields deep: GetSub returns a reference to o.mid.sub, the only Sub inside Outer, so the store lands in o.mid (field 1). Use(o.mid.sub.r) after short's scope is E0505 at `&short`. Reading step r (index 0 of Sub) against Outer names o.a: accepted
struct Sub {
    r: &i32
}

struct Mid {
    b: &i32
    sub: Sub
}

struct Outer {
    a: &i32
    mid: Mid
}

PutR(x: &i32 into s.r, s: mut Sub) {
    s.r = x
}

GetSub(o: mut Outer): mut Sub {
    return mut o.mid.sub
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, mid: Mid(b: &x0, sub: Sub(r: &x0)))
    if Cond() {
        short: i32 = 2
        PutR(&short, GetSub(mut o)) // <- E0505
    }
    Use(o.mid.sub.r)
}
