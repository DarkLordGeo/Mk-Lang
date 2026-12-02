// verdict: reject E0505
// note: as WT-n2f-slice with a `&Pt` field whose referent holds no loans: PutP stores a reference to Bad's local pt into h.p, E0505 at the argument
struct Pt {
    x: i32
    y: i32
}

struct Holder {
    p: &Pt
    n: i32
}

PutP(x: &Pt into h.p, h: mut Holder) {
    h.p = x
}

Bad(h: mut Holder) {
    pt := Pt(x: 1, y: 2)
    PutP(&pt, h) // <- E0505
}
