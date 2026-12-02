// verdict: reject E0604
// note: the exported Fwd declares `s: []i32 into h.xs` and passes GetHold(h), which points at h.hold, to `PutY(s: []i32 into q.ys, q: mut Holder)`: the store lands in h.hold.ys, which the clause does not cover, E0604 at the call. Reading step ys (index 0 of Holder) against Outer names h.xs, which has its own depth-2 node: the clause covers it and the store is lost
export struct Holder {
    export ys: []i32
    export n: i32
}

export struct Outer {
    export xs: []i32
    export hold: Holder
}

export PutY(s: []i32 into q.ys, q: mut Holder) {
    q.ys = s
}

export GetHold(o: mut Outer): mut Holder {
    return mut o.hold
}

export Fwd(s: []i32 into h.xs, h: mut Outer) {
    PutY(s, GetHold(h)) // <- E0604
}
