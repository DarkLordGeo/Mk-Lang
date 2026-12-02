// verdict: ok
// rule: R13
// note: a construction of another module's exported struct forms its mut field after its other fields
import util

Get(p: &i32): i32 {
    return *p
}

Build() {
    var n: i32 = 1
    b := util.Box(p: mut n, q: Get(&n))
    *b.p = b.q
}

BuildGeneric() {
    var xs := [1, 2, 3]
    b := util.GBox(p: mut xs, q: xs.Len())
    b.p[0] = b.q
}
