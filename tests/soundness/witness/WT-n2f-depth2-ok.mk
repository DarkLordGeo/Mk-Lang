// verdict: ok
// note: the precision twin of WT-n2f-depth2-clause: Fwd declares the store PutB makes, `s: []i32 into h.r.b` (and FwdR the wider `into h.r`), so both forward it
export struct Inner {
    export a: i32
    export b: []i32
}

export struct Holder {
    export r: mut Inner
    export xs: []i32
}

export PutB(s: []i32 into h.r.b, h: mut Holder) {
    h.r.b = s
}

export Fwd(s: []i32 into h.r.b, h: mut Holder) {
    PutB(s, h)
}

export FwdR(s: []i32 into h.r, h: mut Holder) {
    PutB(s, h)
}
