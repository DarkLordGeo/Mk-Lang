// verdict: reject E0605
// Why: G756-dw-inline.mk's hole with HH, with its fields, and Get exported: a caller judges an exported callee by its signature, which names no source for the result (R9), and not by a summary inferred from its body, as it does for a module-private one.
// What: G756-dw-inline.mk's program with HH, with its fields, and Get exported; it is rejected with E0605 at the same line.
// How: the caller's check of a source-less signature result is the only thing that rejects it, and mutant M-D756-result accepts it; G756-dw-inline.mk, whose callee is module-private, is decided by M-D756-result-inferred.
// dw-inline (the Mutex inline in a global struct): Get(): &HH returns &GH, HH { m: Mutex[?&i32] }.
export struct HH {
    export m: Mutex[?&i32]
    export k: int
}

var GH: HH = HH(m: Mutex[?&i32].New(none), k: 0)

export Get(): &HH {
    return &GH
}

Stash(io: Io): int {
    hh := Get()
    var n: i32 = 5
    var g := hh.m.Lock(io) else {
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
    var g := GH.m.Lock(io) else {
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
