// verdict: reject E0505
// note: as WT-n2f-slice with a `mut []i32` field: the store of a slice of Bad's local into h.ms through PutMs lands in the caller's Holder, E0505 at the argument
struct Holder {
    ms: mut []i32
    n: i32
}

PutMs(s: mut []i32 into h.ms, h: mut Holder) {
    h.ms = s
}

Bad(h: mut Holder) {
    var arr: [4]i32 = [1, 2, 3, 4]
    PutMs(mut arr[..], h) // <- E0505
}
