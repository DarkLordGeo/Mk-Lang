// verdict: reject E1102
// note: Wrap declares ends o on a var parameter and points o at other before o.Clear(), so the call ends what other held while a keeps its loan on y; Get then reads y through a after y's block ends (`mk run` prints the dead local's 7). A var parameter never proves ends: E1102 at the signature. Mutant M-ends-var-rebind accepts it
import holds

Wrap(var o: mut holds.O, other: mut holds.O) ends o { // <- E1102
    o = other
    o.Clear()
}

Get(c: bool): int {
    var a := holds.Empty()
    var b := holds.Empty()
    if c {
        y: i32 = 7
        a.Hold(&y)
        Wrap(mut a, mut b)
    }
    return a.Read()
}
