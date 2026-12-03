// verdict: reject E0605
// Why: G756-b27a.mk's hole with Get exported: a caller judges an exported callee by its signature, which names no source for the result (R9), and not by a summary inferred from its body, as it does for a module-private one.
// What: G756-b27a.mk's program with Get exported; it is rejected with E0605 at the same line.
// How: the caller's check of a source-less signature result is the only thing that rejects it, and mutant M-D756-result accepts it; G756-b27a.mk, whose callee is module-private, is decided by M-D756-result-inferred.
// B27a, with no keep: a function returns a reference to a
// global Mutex[?&i32]; a local's reference is stored through it; the frame
// ends, the stack is clobbered, and the global is read directly. Expect a
// reject (E0605 or a loan error); an accept that prints a changed value is
// a base-checker hole.
var GM: Mutex[?&i32] = Mutex[?&i32].New(none)

export Get(): &Mutex[?&i32] {
    return &GM
}

Stash(io: Io): int {
    m := Get()
    var n: i32 = 5
    var g := m.Lock(io) else {
        return -2
    }
    g.Store(some(&n)) // <- E0605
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
