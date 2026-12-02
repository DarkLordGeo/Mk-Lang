// verdict: reject E0505
// note: `PutSlice(s: []i32 into h.xs, h: mut Holder)` stores s into the field xs of what h points at. Bad forwards its own parameter h and passes a slice of its local arr, so the store lands in the caller's Holder and must be E0505 at the argument. The field xs has its own depth-2 node (a slice of i32 cannot alias another field), and that node holds no loans, so a store sent only through it reaches nothing: accepted, Main reads arr's dead frame through h.xs
struct Holder {
    xs: []i32
    n: i32
}

PutSlice(s: []i32 into h.xs, h: mut Holder) {
    h.xs = s
}

Bad(h: mut Holder) {
    var arr: [4]i32 = [1, 2, 3, 4]
    PutSlice(arr[..], h) // <- E0505
}

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    g: [1]i32 = [9]
    var h := Holder(xs: g[..], n: 0)
    Bad(mut h)
    v := h.xs[0]
    try Print(mut out, "v={v}\n", (v: v))
}
