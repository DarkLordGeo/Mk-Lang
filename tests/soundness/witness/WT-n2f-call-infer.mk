// verdict: reject E0505
// note: a private Fwd passes GetHold(h), a reference to h.hold, to `PutY(s: []i32 into q.ys, q: mut Holder)`, so Fwd's inferred store is s into h.hold.ys. Caller overwrites o.xs but not o.hold, and o.hold.ys[0] reads short after its scope: E0505 at `short[..]`. Reading step ys against Outer infers s into h.xs: accepted
struct Holder {
    ys: []i32
    n: i32
}

struct Outer {
    xs: []i32
    hold: Holder
}

PutY(s: []i32 into q.ys, q: mut Holder) {
    q.ys = s
}

GetHold(o: mut Outer): mut Holder {
    return mut o.hold
}

Fwd(s: []i32, h: mut Outer) {
    PutY(s, GetHold(h))
}

Caller() {
    long: [2]i32 = [1, 2]
    var o := Outer(xs: long[..], hold: Holder(ys: long[..], n: 0))
    if Cond() {
        short: [2]i32 = [4242, 4243]
        Fwd(short[..], mut o) // <- E0505
        o.xs = long[..]
    }
    _ = o.hold.ys[0]
}
