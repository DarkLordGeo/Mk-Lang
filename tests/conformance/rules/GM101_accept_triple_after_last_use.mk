// verdict: ok
// rule: R18
// Why: three disjoint exclusive views may coexist under one receiver loan.
// What: writes through GetManyMut3 results and reuses the receiver afterward.
// How: an array field and both pools are used through their public methods.

import std.mem

struct BoxedValues {
    values: [3]int
    sibling: int
}

WriteTriple[T](a: mut T, b: mut T, c: mut T) {
    Swap(a, b)
    Swap(b, c)
}

export Main(sys: &System): OutOfMemory!void {
    var s := BoxedValues(values: [1, 2, 3], sibling: 0)
    (a, b, c) := s.values.GetManyMut3(0, 1, 2).Must()
    s.sibling = 4
    WriteTriple(a, b, c)
    Assert(s.values[0] == 2 && s.values[1] == 3 && s.values[2] == 1)
    Assert(s.sibling == 4)

    var p := mem.Pool[int].New(sys.arena)
    h1 := try p.Add(1)
    h2 := try p.Add(2)
    h3 := try p.Add(3)
    (a: pa, b: pb, c: pc) := p.GetManyMut3(h1, h2, h3).Must()
    WriteTriple(pa, pb, pc)
    Assert(*p.Get(h1).Must() == 2 && *p.Get(h2).Must() == 3 && *p.Get(h3).Must() == 1)

    alloc := sys.heap.Alloc()
    var hp := mem.HeapPool[int].New(alloc)
    onerr hp.Free(alloc)
    k1 := try hp.Add(alloc, 1)
    k2 := try hp.Add(alloc, 2)
    k3 := try hp.Add(alloc, 3)
    (a: ha, b: hb, c: hc) := hp.GetManyMut3(k1, k2, k3).Must()
    WriteTriple(ha, hb, hc)
    Assert(*hp.Get(k1).Must() == 2 && *hp.Get(k2).Must() == 3 && *hp.Get(k3).Must() == 1)
    hp.Free(alloc)
}
