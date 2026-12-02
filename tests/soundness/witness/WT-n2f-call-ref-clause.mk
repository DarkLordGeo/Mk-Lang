// verdict: reject E0604
// note: GetP returns `mut *o.p`, what h.p points at, and its result carries only the loan of all of h, like a reference to a field inline in h. So `PutY(s, GetP(h))` may store into h.hold.ys (the one Holder inline in Outer) or into what h's references reach: the clause `s: []i32 into h.hold` does not cover the second, E0604 at the call. Storing what the references reach at the inline place's path h.hold.ys accepts it, and a caller's h.p referent then holds s unseen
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

export Fwd(s: []i32 into h.hold, h: mut Outer) {
    PutY(s, GetP(h)) // <- E0604
}
