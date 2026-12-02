// verdict: reject E0501
// rule: R18
// Why: any live result field must keep the borrowed receiver exclusive.
// What: GetManyMut3 conflicts with receiver writes while its third field lives.
// How: use the third field after an attempted write through each receiver.

import std.mem

WriteSlice(xs: mut []int) {
    r := xs.GetManyMut3(0, 1, 2).Must()
    xs.Swap(0, 2) // <- E0501
    *r.c = 5
}

WritePool(p: mut mem.Pool[int], a: mem.Handle[int], b: mem.Handle[int], c: mem.Handle[int]) {
    r := p.GetManyMut3(a, b, c).Must()
    _ = p.Free(c) // <- E0501
    *r.c = 5
}

WriteHeapPool(p: mut mem.HeapPool[int], a: mem.Handle[int], b: mem.Handle[int], c: mem.Handle[int]) {
    r := p.GetManyMut3(a, b, c).Must()
    _ = p.Remove(c) // <- E0501
    *r.c = 5
}
