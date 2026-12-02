// verdict: ok
// note: the precision twin of WT-n2f-call-clause: Fwd declares `s: []i32 into h.hold.ys`, which covers the store PutY makes through GetHold(h), a reference to h.hold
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

export Fwd(s: []i32 into h.hold.ys, h: mut Outer) {
    PutY(s, GetHold(h))
}
