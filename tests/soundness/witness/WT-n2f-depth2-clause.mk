// verdict: reject E0604
// note: the exported Fwd declares `s: []i32 into h.xs` but forwards s to `PutB(s: []i32 into h.r.b, h: mut Holder)`, which writes into what h.r points at: the store's path in h is r.b, not xs, so the clause does not cover it, E0604 at the call. Reading PutB's second step (b, index 1 of Inner) against Holder names xs and accepts it, and a caller that replaces h.xs keeps a dangling h.r.b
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

export Fwd(s: []i32 into h.xs, h: mut Holder) {
    PutB(s, h) // <- E0604
}
