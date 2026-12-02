// verdict: reject E1102
// note: WT-ends-var-rebind in a generic function: the instantiation does not matter, a var parameter never proves ends. E1102 at the signature
import holds

Wrap[T](var o: mut holds.O, other: mut holds.O, t: &T) ends o { // <- E1102
    o = other
    o.Clear()
}

Get(c: bool): int {
    var a := holds.Empty()
    var b := holds.Empty()
    if c {
        y: i32 = 7
        a.Hold(&y)
        Wrap(mut a, mut b, &c)
    }
    return a.Read()
}
