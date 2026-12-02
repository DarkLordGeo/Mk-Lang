// verdict: reject E0604
// note: as WT-n2f-call-clause with Holder two fields deep: GetHold(h) points at h.mid.hold, so PutY's store lands in h.mid.hold.ys, which `s: []i32 into h.xs` does not cover, E0604 at the call
export struct Holder {
    export ys: []i32
    export n: i32
}

export struct Mid {
    export k: i32
    export hold: Holder
}

export struct Outer {
    export xs: []i32
    export mid: Mid
}

export PutY(s: []i32 into q.ys, q: mut Holder) {
    q.ys = s
}

export GetHold(o: mut Outer): mut Holder {
    return mut o.mid.hold
}

export Fwd(s: []i32 into h.xs, h: mut Outer) {
    PutY(s, GetHold(h)) // <- E0604
}
