// verdict: ok
// note: the precision twin of WT-n2f-call-ref-clause: `s: []i32 into h` covers every place PutY's store through GetP(h) may land in
export struct Holder {
    export ys: []i32
    export n: i32
}

export struct Outer {
    export xs: []i32
    export hold: Holder
    export p: mut Holder
}

export PutY(s: []i32 into q.ys, q: mut Holder) {
    q.ys = s
}

export GetP(o: mut Outer): mut Holder {
    return mut *o.p
}

export Fwd(s: []i32 into h, h: mut Outer) {
    PutY(s, GetP(h))
}
