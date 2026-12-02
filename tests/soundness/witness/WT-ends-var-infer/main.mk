// verdict: reject E0505
// note: the inferred form of WT-ends-var-rebind: the private Wrap has no ends clause, and its body ends o only after pointing o at other, so the call must not end what a held. A var parameter is not in the inferred must-end set, so a still holds y when y's block ends: E0505 at &y. Mutant M-ends-var-infer accepts it and `mk run` reads the dead local
import holds

Wrap(var o: mut holds.O, other: mut holds.O) {
    o = other
    o.Clear()
}

Get(c: bool): int {
    var a := holds.Empty()
    var b := holds.Empty()
    if c {
        y: i32 = 7
        a.Hold(&y) // <- E0505
        Wrap(mut a, mut b)
    }
    return a.Read()
}
