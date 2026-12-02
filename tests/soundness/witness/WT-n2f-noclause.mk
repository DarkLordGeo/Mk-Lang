// verdict: reject E0604
// note: as WT-n2f-slice with the slice a parameter of the exported Bad, which declares no store: passing s on to PutSlice stores it into h.xs, which needs `s: []i32 into h` (or `into h.xs`) on Bad, E0604 at the argument
export struct Holder {
    export xs: []i32
    export n: i32
}

export PutSlice(s: []i32 into h.xs, h: mut Holder) {
    h.xs = s
}

export Bad(h: mut Holder, s: []i32) {
    PutSlice(s, h) // <- E0604
}
