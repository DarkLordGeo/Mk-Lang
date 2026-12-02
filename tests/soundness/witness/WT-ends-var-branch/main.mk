// verdict: reject E1102
// note: WT-ends-var-rebind with the assignment on one branch only: when c holds, o.Clear() ends what other held. E1102 at the signature
import holds

Wrap(var o: mut holds.O, other: mut holds.O, c: bool) ends o { // <- E1102
    if c {
        o = other
    }
    o.Clear()
}

Get(c: bool): int {
    var a := holds.Empty()
    var b := holds.Empty()
    if c {
        y: i32 = 7
        a.Hold(&y)
        Wrap(mut a, mut b, c)
    }
    return a.Read()
}
