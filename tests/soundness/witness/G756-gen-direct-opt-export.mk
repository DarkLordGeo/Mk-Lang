// verdict: reject E0602
// Why: G756-gen-direct-opt.mk's hole with Pick2 exported: a caller judges an exported callee by its signature, which names no source for the result (R9), and not by a summary inferred from its body, as it does for a module-private one.
// What: G756-gen-direct-opt.mk's program with Pick2 exported; it is rejected with E0602 at the same line.
// How: the caller's check of a source-less signature result is the only thing that rejects it, and mutant M-D756-gen-direct accepts it; G756-gen-direct-opt.mk, whose callee is module-private, is decided by M-D756-result-inferred.
var GM: Mutex[?&i32] = Mutex[?&i32].New(none)

Get(): &Mutex[?&i32] {
    return &GM
}

export Pick2[T](): ?&T {
    if T is Mutex[?&i32] {
        return some(Get())
    }
    return none
}

Launder[T](k: &i32): ?&T from k {
    _ = k
    return Pick2[T]() // <- E0602
}

Stash(io: Io, depth: int): int {
    if depth > 0 {
        return depth - Stash(io, depth - 1)
    }
    k: i32 = 0
    var n: i32 = 5
    if m := Launder[Mutex[?&i32]](&k) {
        var g := m.Lock(io) else {
            return -2
        }
        g.Store(some(&n))
        g.Unlock()
    }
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
