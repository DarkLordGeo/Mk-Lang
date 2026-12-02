// verdict: reject E0505
// note: `PutY(s: []i32 into q.ys, q: mut Holder)` called as `PutY(short[..], GetHold(mut o))`: the result points at o.hold, so the store lands in o.hold (field 1). Overwriting o.xs does not clear it, and o.hold.ys[0] reads short after its scope: E0505 at `short[..]`. Reading step ys (index 0 of Holder) against Outer names o.xs, which the next line overwrites: accepted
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

Caller() {
    long: [2]i32 = [1, 2]
    var o := Outer(xs: long[..], hold: Holder(ys: long[..], n: 0))
    if Cond() {
        short: [2]i32 = [3, 4]
        PutY(short[..], GetHold(mut o)) // <- E0505
        o.xs = long[..]
    }
    _ = o.hold.ys[0]
}
