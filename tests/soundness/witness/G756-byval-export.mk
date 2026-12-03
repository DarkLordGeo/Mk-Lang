// verdict: reject E0605
// Why: G756-byval.mk's hole with W, with its fields, and MkW exported: a caller judges an exported callee by its signature, which names no source for the result (R9), and not by a summary inferred from its body, as it does for a module-private one.
// What: G756-byval.mk's program with W, with its fields, and MkW exported; it is rejected with E0605 at the same line.
// How: the caller's check of a source-less signature result is the only thing that rejects it, and mutant M-D756-result accepts it; G756-byval.mk, whose callee is module-private, is decided by M-D756-result-inferred.
// The loan-free struct passed through a by-value identity function.
var GM: Mutex[?&i32] = Mutex[?&i32].New(none)

export struct W {
    export m: &Mutex[?&i32]
    export k: int
}

export MkW(): W {
    return W(m: &GM, k: 1)
}

Id(w: W): W {
    return w
}

Stash(io: Io, depth: int): int {
    if depth > 0 {
        return depth - Stash(io, depth - 1)
    }
    w := Id(MkW())
    var n: i32 = 5
    var g := w.m.Lock(io) else {
        return -2
    }
    g.Store(some(&n)) // <- E0605
    g.Unlock()
    return 0
}

Paint(depth: int, p: &i32): i32 {
    var x: [64]i32 = [*p; 64]
    if depth == 0 {
        return x[3]
    }
    return Paint(depth - 1, &x[1]) +% x[2]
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
    if Stash(sys.io, 3) == -1000 {
        return
    }
    before := Read(sys.io)
    var c: i32 = 1515870810
    _ = Paint(8, &c)
    after := Read(sys.io)
    try sys.Print("before {before} after {after}\n", (before, after))
}
