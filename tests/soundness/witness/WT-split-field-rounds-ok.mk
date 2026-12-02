// verdict: ok
// note: Put's two clauses run in rounds: the first stores &w.v, a borrow of a field behind the reference w, into o.q, so later rounds see that loan in what the argument holds. It is stored, not the argument's own: the argument still points at all of o, so the store of short lands in o.r alone, which is replaced before short dies, and o.a and o.q never hold short
struct Inner {
    v: i32
}

struct S {
    r: &i32
    q: &i32
    a: &i32
}

Put(x: &i32 into s.r, y: &i32 into s.q, s: mut S) {
    s.r = x
    s.q = y
}

Caller(w: &Inner) {
    g: i32 = 1
    var o := S(r: &g, q: &g, a: &g)
    if Cond() {
        short: i32 = 2
        Put(&short, &w.v, mut o)
        o.r = &g
    }
    Use(o.a)
    Use(o.q)
}
