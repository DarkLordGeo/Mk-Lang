// verdict: ok
// Why: the static node of a const is made once per body, at its first sight, and taking `&k.D` there must not make it judged by type for the copy that follows.
// What: G takes `&k.D`, then copies k.D, puts the caller's slice in it and returns it under `from d`; the program is accepted.
// How: if the first sight, `&k.D`, judged the const by its type, the copy would hold a static that takes stores: E0602 at the return, where the copy alone is ok (G756-const-mutexref-ok). The const is judged on its value either way; mutant M-D756-constvalue-precision judges it by its type and gives that E0602.
import k

G(d: []u8): k.L from d {
    p := &k.D
    _ = p
    var l := k.D
    l.d = d
    return l
}

export Main(sys: &System): WriteError!void {
    var b: [2]u8 = [1, 2]
    l := G(b[..])
    try sys.Print("{n}\n", (n: l.d.Len()))
}
