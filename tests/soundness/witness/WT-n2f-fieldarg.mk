// verdict: reject E0505
// note: Bad passes `mut h.sub` of its parameter h to `PutY(s: []i32 into q.ys, q: mut Sub)` with a slice of its local arr. The step ys is Sub's field 0, while Holder's field 0, xs, has its own depth-2 node: the store must land in h's struct, E0505 at the argument, not only in xs's node, which holds no loans
struct Sub {
    ys: []i32
}

struct Holder {
    xs: []i32
    sub: Sub
}

PutY(s: []i32 into q.ys, q: mut Sub) {
    q.ys = s
}

Bad(h: mut Holder) {
    var arr: [4]i32 = [1, 2, 3, 4]
    PutY(arr[..], mut h.sub) // <- E0505
}
