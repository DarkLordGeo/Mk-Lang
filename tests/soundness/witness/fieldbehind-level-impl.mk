// verdict: reject E0505
// Why: an impl method's result is a call's value: it may point below its receiver's referent.
// What: F reads r.a of r := q.Next(), and H's Next returns the H self.nx points at, g, whose a holds the loan on y.
// How: q.Next() holds q's loan of the referent and, H reaching itself through ?&H, q's inner loan: r.a is read below mh as well as at mh.a, so keep holds g's loan. Read only as mh's field a it was the loan on x, and keep reads y's dead slot.
interface Linked {
    Next(&self): &Self
}

impl Linked for H {
    Next(&self): &H {
        return match self.nx {
            some(t) { t }
            none { self }
        }
    }
}

F(q: &H, d: &i32): &i32 {
    r := q.Next()
    return r.a
}

struct H {
    a: &i32
    nx: ?&H
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(&g))
        keep = F(&mh, &x) // <- E0505
    }
    Use(keep)
}
