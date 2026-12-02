// verdict: reject E0505
// note: a private Fwd forwards s and h to `PutB(s: []i32 into h.r.b, h: mut Holder)`, so Fwd's inferred store is s into h.r.b, a path of two steps whose second indexes Inner, not Holder. Caller's h.r points at inner, so the store of short reaches inner, E0505 at `short[..]`. Reading the second step against Holder (xs, whose node holds no loans) drops the store from Fwd's summary: accepted, h.r.b[0] reads short after its scope
struct Inner {
    a: i32
    b: []i32
}

struct Holder {
    r: mut Inner
    xs: []i32
}

PutB(s: []i32 into h.r.b, h: mut Holder) {
    h.r.b = s
}

Fwd(s: []i32, h: mut Holder) {
    PutB(s, h)
}

Caller() {
    long: [2]i32 = [1, 2]
    var inner := Inner(a: 0, b: long[..])
    var h := Holder(r: mut inner, xs: long[..])
    if Cond() {
        short: [2]i32 = [3, 4]
        Fwd(short[..], mut h) // <- E0505
        h.xs = long[..]
    }
    _ = h.r.b[0]
}
