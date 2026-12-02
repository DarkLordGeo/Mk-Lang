// verdict: reject E0505
// note: as WT-split-field through a generic callee: PutR[T] stores a &T into s.r of a Sub[T], called on o's field 1, E0505 at `&short`
struct Sub[T] {
    r: &T
}

struct Outer {
    a: &i32
    sub: Sub[i32]
}

PutR[T](x: &T into s.r, s: mut Sub[T]) {
    s.r = x
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, sub: Sub[i32](r: &x0))
    if Cond() {
        short: i32 = 2
        PutR(&short, mut o.sub) // <- E0505
    }
    Use(o.sub.r)
}
