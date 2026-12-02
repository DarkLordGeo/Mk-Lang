// verdict: reject E0505
// note: as WT-n2f-slice through a generic callee: PutSlice[T] stores a []T into h.xs of a Holder[T]; Bad's parameter is the concrete Holder[i32], whose xs has its own depth-2 node, and the store of Bad's local is E0505 at the argument
struct Holder[T: Plain] {
    xs: []T
    n: i32
}

PutSlice[T: Plain](s: []T into h.xs, h: mut Holder[T]) {
    h.xs = s
}

Bad(h: mut Holder[i32]) {
    var arr: [4]i32 = [1, 2, 3, 4]
    PutSlice(arr[..], h) // <- E0505
}
