// verdict: reject E0604
// note: the exported Fwd declares `s: []i32 into h.xs` and passes `mut h.sub` to `PutY(s: []i32 into q.ys, q: mut Sub)`: the store lands in h.sub.ys, whose path in h is sub.ys, so the clause does not cover it, E0604 at the call. Reading PutY's step (ys, index 0 of Sub) against Holder names xs, Holder's field 0 with its own depth-2 node, and drops the store into h
export struct Sub {
    export ys: []i32
}

export struct Holder {
    export xs: []i32
    export sub: Sub
}

export PutY(s: []i32 into q.ys, q: mut Sub) {
    q.ys = s
}

export Fwd(s: []i32 into h.xs, h: mut Holder) {
    PutY(s, mut h.sub) // <- E0604
}
