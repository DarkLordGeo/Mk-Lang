// verdict: reject E0501
// rule: R18
// Why: any live result element must keep the borrowed receiver exclusive.
// What: GetManyMut results conflict with calls that write the receiver.
// How: keep an indexed element or its reborrow live across a receiver call.

import std.mem

WriteSlice(xs: mut []int) {
    refs := xs.GetManyMut([0, 1, 2, 3]).Must()
    last := mut *refs[3]
    xs.Swap(0, 2) // <- E0501
    *last = 5
}

WritePool(p: mut mem.Pool[int], a: mem.Handle[int], b: mem.Handle[int]) {
    refs := p.GetManyMut([a, b]).Must()
    _ = p.Free(b) // <- E0501
    *refs[1] = 5
}

WriteHeapPool(p: mut mem.HeapPool[int], a: mem.Handle[int], b: mem.Handle[int]) {
    refs := p.GetManyMut[2]([a, b]).Must()
    last := mut *refs[1]
    _ = p.Remove(b) // <- E0501
    *last = 5
}
