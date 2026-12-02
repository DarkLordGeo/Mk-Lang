// verdict: reject E0505
// note: as WT-n2f-slice through a method: `Holder.Put(mut self, s: []i32 into self.xs)` called on Bad's parameter stores a slice of Bad's local into the caller's Holder, E0505 at the argument
struct Holder {
    xs: []i32
    n: i32
}

Holder.Put(mut self, s: []i32 into self.xs) {
    self.xs = s
}

Bad(h: mut Holder) {
    var arr: [4]i32 = [1, 2, 3, 4]
    h.Put(arr[..]) // <- E0505
}
