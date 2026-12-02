// verdict: reject E0505
// note: `PutB(s: []i32 into h.r.b, h: mut Holder)` writes through h.r, a `mut Inner` field with its own depth-2 node, into Inner's field b (index 1). Holder's own field 1, xs, has a depth-2 node too; the second step must not be read as an index into Holder. Bad passes a slice of its local arr, and the store lands in what the caller's h.r points at: E0505 at the argument. Reading step 1 as Holder.xs sends the store only through xs's node, which holds no loans, and accepts it
struct Inner {
    a: i32
    b: []i32
}

struct Holder {
    r: mut Inner
    xs: []i32
}

PutB(s: []i32 into h.r.b, h: mut Holder) {
    h.r.b = s
}

Bad(h: mut Holder) {
    var arr: [4]i32 = [1, 2, 3, 4]
    PutB(arr[..], h) // <- E0505
}
