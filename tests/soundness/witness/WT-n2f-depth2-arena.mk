// verdict: reject E0604
// note: Holder's field 1 is an allocator reference, ar: &Arena, and PutB's path h.r.b has b, Inner's field 1, as its second step. Read against Holder, that step names ar: the store goes to h's allocator node at path r.b, so Fwd's `into h.ar` is taken to cover it and FwdOk's exact `into h.r.b` is refused. The store lands in what h.r points at: Fwd is E0604 and FwdOk is fine. Accepting Fwd lets a caller that replaces h.ar keep a dangling h.r.b
export struct Inner {
    export a: i32
    export b: []i32
}

export struct Holder {
    export r: mut Inner
    export ar: &Arena
}

export PutB(s: []i32 into h.r.b, h: mut Holder) {
    h.r.b = s
}

export Fwd(s: []i32 into h.ar, h: mut Holder) {
    PutB(s, h) // <- E0604
}

export FwdOk(s: []i32 into h.r.b, h: mut Holder) {
    PutB(s, h)
}
