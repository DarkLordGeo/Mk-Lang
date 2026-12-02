// verdict: ok
// note: the precision twin of WT-n2f-fieldarg: Fwd declares `s: []i32 into h.sub`, which covers the store into h.sub.ys that PutY makes through `mut h.sub`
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

export Fwd(s: []i32 into h.sub, h: mut Holder) {
    PutY(s, mut h.sub)
}
