// verdict: reject E0505
// note: Outer holds two values of Sub, so the place the call result points at is not known from its type: the store of short lands in every field of o, and Use(o.a) after short's scope is E0505 at `&short`, whichever Sub GetSub returns
struct Sub {
    r: &i32
}

struct Outer {
    s1: Sub
    a: &i32
    s2: Sub
}

PutR(x: &i32 into s.r, s: mut Sub) {
    s.r = x
}

GetSub(o: mut Outer): mut Sub {
    return mut o.s2
}

Caller() {
    x0: i32 = 1
    var o := Outer(s1: Sub(r: &x0), a: &x0, s2: Sub(r: &x0))
    if Cond() {
        short: i32 = 2
        PutR(&short, GetSub(mut o)) // <- E0505
        o.s1 = Sub(r: &x0)
        o.s2 = Sub(r: &x0)
    }
    Use(o.a)
}
