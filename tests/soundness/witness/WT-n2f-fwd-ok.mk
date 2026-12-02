// verdict: ok
// note: the precision twin of WT-n2f-noclause: Fwd declares `s: []i32 into h.xs` and FwdWhole `s: []i32 into h`, and both forward s and h to PutSlice, whose store is the one they declare
export struct Holder {
    export xs: []i32
    export n: i32
}

export PutSlice(s: []i32 into h.xs, h: mut Holder) {
    h.xs = s
}

export Fwd(s: []i32 into h.xs, h: mut Holder) {
    PutSlice(s, h)
}

export FwdWhole(s: []i32 into h, h: mut Holder) {
    PutSlice(s, h)
}
