// verdict: ok
// note: the precision twin of WT-n2f-call-nested-clause: `s: []i32 into h.mid.hold` covers the store PutY makes through GetHold(h), a reference to h.mid.hold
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

export Fwd(s: []i32 into h.mid.hold, h: mut Outer) {
    PutY(s, GetHold(h))
}
