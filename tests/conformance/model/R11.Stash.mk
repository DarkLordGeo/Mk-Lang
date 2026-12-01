// verdict: reject E0604
// case: R11.Stash
export struct Holder {
    export slot: &Cell[&i32]
}

Put(c: &Cell[&i32], v: &i32 into c) {
    c.Store(v)
}

export Stash(h: &Holder, v: &i32) {
    Put(h.slot, v) // <- E0604
}
