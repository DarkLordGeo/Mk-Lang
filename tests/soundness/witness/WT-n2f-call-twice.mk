// verdict: reject E0604
// note: Outer holds two values of Holder, so the place GetH2(h)'s result points at is not known from its type: PutY's store may land in h.h1.ys or h.h2.ys, and `s: []i32 into h.h1` does not cover h.h2, E0604 at the call. Taking the first Holder inside Outer as the place accepts it, and the store into h.h2 is lost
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

export Fwd(s: []i32 into h.h1, h: mut Outer) {
    PutY(s, GetH2(h)) // <- E0604
}
