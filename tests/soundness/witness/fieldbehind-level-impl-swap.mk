// verdict: reject E0505
// Why: a read below the referent must not lose the referent's own field: the twin of fieldbehind-level-impl with the two nodes' a swapped.
// What: mh.a holds the loan on y, g.a the loan on x; F reads r.a of an impl method's result.
// How: the result is read below mh as well as at mh.a, and both reads keep the top node's loan on y, which ends first.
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
        g := H(a: &x, nx: none)
        mh := H(a: &y, nx: some(&g))
        keep = F(&mh, &x) // <- E0505
    }
    Use(keep)
}
