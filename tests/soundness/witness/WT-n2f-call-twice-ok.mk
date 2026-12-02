// verdict: ok
// note: the precision twin of WT-n2f-call-twice: `s: []i32 into h` covers both Holder fields, either of which GetH2(h)'s result may point at
export struct Holder {
    export ys: []i32
    export n: i32
}

export struct Outer {
    export xs: []i32
    export h1: Holder
    export h2: Holder
}

export PutY(s: []i32 into q.ys, q: mut Holder) {
    q.ys = s
}

export GetH2(o: mut Outer): mut Holder {
    return mut o.h2
}

export Fwd(s: []i32 into h, h: mut Outer) {
    PutY(s, GetH2(h))
}
