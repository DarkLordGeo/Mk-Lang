// verdict: ok
// note: the precision twin of WT-ends-var-rebind: a var parameter that is not in ends may be assigned, and o, not var, proves ends o through o.Clear() on every path, so a holds nothing after the call and y may end
import holds

Wrap(o: mut holds.O, var n: int) ends o {
    n += 1
    if n > 3 {
        o.Clear()
    } else {
        o.Clear()
    }
}

Get(c: bool): int {
    var a := holds.Empty()
    if c {
        y: i32 = 7
        a.Hold(&y)
        Wrap(mut a, 2)
    }
    return a.Read()
}
