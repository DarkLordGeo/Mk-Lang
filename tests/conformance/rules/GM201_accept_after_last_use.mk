// verdict: ok
// rule: R18
// Why: disjoint mutable elements may coexist under one receiver loan.
// What: uses and ends array loans from GetManyMut on a slice and both pools.
// How: write through the results and call each receiver again after last use.

import std.mem

struct Batch {
    values: [4]int
    sibling: int
}

Put[T: Plain](slot: mut T, value: T) {
    *slot = value
}

export Main(sys: &System): OutOfMemory!void {
    var batch := Batch(values: [1, 2, 3, 4], sibling: 0)
    refs := batch.values.GetManyMut([3, 0, 2, 1]).Must()
    batch.sibling = 9
    *refs[0] = 40
    last := mut *refs[3]
    Put(last, 20)
    batch.values.Swap(1, 3)
    Assert(batch.values[1] == 40 && batch.values[3] == 20 && batch.sibling == 9)

    var pool := mem.Pool[int].New(sys.arena)
    a := try pool.Add(1)
    b := try pool.Add(2)
    values := pool.GetManyMut([b, a]).Must()
    Put(mut *values[0], 30)
    *values[1] = 40
    Assert(*pool.Get(a).Must() == 40 && *pool.Get(b).Must() == 30)
    Assert(pool.Free(a))

    alloc := sys.heap.Alloc()
    var heap := mem.HeapPool[int].New(alloc)
    defer heap.Free(alloc)
    c := try heap.Add(alloc, 3)
    d := try heap.Add(alloc, 4)
    items := heap.GetManyMut[2]([d, c]).Must()
    *items[0] = 50
    Put(mut *items[1], 60)
    Assert(*heap.Get(c).Must() == 60 && *heap.Get(d).Must() == 50)
    Assert(heap.Remove(d))
}
