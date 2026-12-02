// verdict: reject E0505
// note: as WT-n2f-slice with a `mut i32` field: PutM stores a mut reference to Bad's local v into h.m, E0505 at the argument
struct Holder {
    m: mut i32
    n: i32
}

PutM(x: mut i32 into h.m, h: mut Holder) {
    h.m = x
}

Bad(h: mut Holder) {
    var v: i32 = 1
    PutM(mut v, h) // <- E0505
}
