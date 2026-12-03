// verdict: reject E0605
// Why: G756-dw-struct.mk's hole with W, with its fields, and Get exported: a caller judges an exported callee by its signature, which names no source for the result (R9), and not by a summary inferred from its body, as it does for a module-private one.
// What: G756-dw-struct.mk's program with W, with its fields, and Get exported; it is rejected with E0605 at the same line.
// How: the caller's check of a source-less signature result is the only thing that rejects it, and mutant M-D756-result accepts it; G756-dw-struct.mk, whose callee is module-private, is decided by M-D756-result-inferred.
// A loan-free struct result: Get(): W with W { m: &Mutex[?&i32] } pointing at the global
// GM; Stash stores &n through it by a direct write. Expect a reject (E0605); an accept printing a
// value other than 5 read Stash's dead frame.
var GM: Mutex[?&i32] = Mutex[?&i32].New(none)

export struct W {
    export m: &Mutex[?&i32]
}

export Get(): W {
    return W(m: &GM)
}

Stash(io: Io): int {
    w := Get()
    var n: i32 = 5
    var g := w.m.Lock(io) else {
        return -2
    }
    p := g.Mut()
    *p = some(&n) // <- E0605
    g.Unlock()
    return 0
}

Clobber(v: i32): i32 {
    var buf: [256]i32 = [v; 256]
    var s: i32 = 0
    for i in 0..256 {
        buf[i] = buf[i] +% Trunc[i32](i)
        s = s +% buf[i]
    }
    return s
}

Read(io: Io): i32 {
    var g := GM.Lock(io) else {
        return -1
    }
    var v: i32 = -1
    if r := *g.Ref() {
        v = *r
    }
    g.Unlock()
    return v
}

export Main(sys: &System): WriteError!void {
    st: fn(Io): int = Stash
    if st(sys.io) != 0 {
        return
    }
    before := Read(sys.io)
    cl: fn(i32): i32 = Clobber
    _ = cl(1000000)
    after := Read(sys.io)
    try sys.Print("before {before} after {after}\n", (before, after))
}
