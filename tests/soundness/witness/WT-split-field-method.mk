// verdict: reject E0505
// note: as WT-split-field through a method: `Sub.Put(mut self, x: &i32 into self.r)` called as o.sub.Put(&short) stores short into o's field 1, E0505 at `&short`
struct Sub {
    r: &i32
}

struct Outer {
    a: &i32
    sub: Sub
}

Sub.Put(mut self, x: &i32 into self.r) {
    self.r = x
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, sub: Sub(r: &x0))
    if Cond() {
        short: i32 = 2
        o.sub.Put(&short) // <- E0505
    }
    Use(o.sub.r)
}
