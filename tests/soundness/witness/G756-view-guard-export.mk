// verdict: reject E0605
// Why: G756-view-guard.mk's hole with LockS exported: a caller judges an exported callee by its signature, which names no source for the result (R9), and not by a summary inferred from its body, as it does for a module-private one.
// What: G756-view-guard.mk's program with LockS exported; it is rejected with E0605 at the same line.
// How: the caller's check of a source-less signature result is the only thing that rejects it, and mutants M-D756-result and M-D756-view accept it; G756-view-guard.mk, whose callee is module-private, is decided by M-D756-result-inferred.
import std.atomic

var GS: atomic.Spin[?&i32] = atomic.Spin[?&i32].New(none)

export LockS(): atomic.SpinGuard[?&i32] {
    return GS.Lock()
}

Stash(depth: int): int {
    if depth > 0 {
        return depth - Stash(depth - 1)
    }
    var n: i32 = 5
    var g := LockS()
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

Read(): i32 {
    var g := GS.Lock()
    var v: i32 = -1
    if r := *g.Ref() {
        v = *r
    }
    g.Unlock()
    return v
}

export Main(sys: &System): WriteError!void {
    if Stash(3) == -1000 {
        return
    }
    before := Read()
    var c: i32 = 1515870810
    _ = Paint(8, &c)
    after := Read()
    try sys.Print("before {before} after {after}\n", (before, after))
}
