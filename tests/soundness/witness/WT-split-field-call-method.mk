// verdict: reject E0505
// note: as WT-split-field-call through a method: `o.SubOf()` returns a reference to o.sub carrying the loan of all of o, and `Sub.Put(mut self, x: &i32 into self.r)` on it stores short into o.sub, E0505 at `&short`. Reading step r against Outer names o.a: accepted
struct Sub {
    r: &i32
}

struct Outer {
    a: &i32
    sub: Sub
}

Sub.Put(mut self, x: &i32 into self.r) {
    self.r = x
}

Outer.SubOf(mut self): mut Sub {
    return mut self.sub
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, sub: Sub(r: &x0))
    if Cond() {
        short: i32 = 2
        o.SubOf().Put(&short) // <- E0505
    }
    Use(o.sub.r)
}
