// verdict: reject E0505
// note: WT-n2f-slice and WT-split-field with the callees in module k: PutSlice stores a slice of Bad's local into the caller's h.xs, and PutR stores short into o's field 1 while its path's step is Sub's field 0. Both stores must land, E0505 at each argument
import k

Bad(h: mut k.Holder) {
    var arr: [4]i32 = [1, 2, 3, 4]
    k.PutSlice(arr[..], h) // <- E0505
}

Caller(c: bool): i32 {
    x0: i32 = 1
    var o := k.Outer(a: &x0, sub: k.Sub(r: &x0))
    if c {
        short: i32 = 2
        k.PutR(&short, mut o.sub) // <- E0505
    }
    return *o.sub.r
}

export Main(sys: &System): WriteError!void {
    g: [1]i32 = [9]
    var h := k.Holder(xs: g[..], n: 0)
    Bad(mut h)
    v := h.xs[0] + Caller(true)
    var out := sys.Stdout()
    try Print(mut out, "v={v}\n", (v: v))
}
