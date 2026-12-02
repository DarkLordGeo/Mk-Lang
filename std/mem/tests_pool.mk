// Why: a Pool must refuse every stale or foreign handle and never panic.
// What: edge tests of Pool's Iter, Sweep and GetPair and its 8-byte Handle:
// an empty pool, stale, retired-slot and equal handles, a sweep of
// everything and of nothing, handles as map keys.
// How: run by `mk test --std=std.mem`; random sequences against a Go model
// of the slot map are std's Go tests. Helper names start with Tp.

test "Handle is 8 bytes, plain, and a map key" (sys: &System) {
    Assert(SizeOf[Handle[int]]() == 8)
    var p := Pool[int].New(sys.arena)
    var m := Map[Handle[int], int].New(sys.arena)
    for i in 0..100 {
        h := try p.Add(i)
        try m.Set(h, i * 2)
    }
    for (handle, value) in p.Iter() {
        Assert(*m.Get(&handle).Must() == *value * 2)
    }
}

test "Iter visits the live values in slot order, skipping freed slots" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    var it := p.Iter()
    Assert(it.Next().IsNone())
    var hs := List[Handle[int]].New(sys.arena)
    for i in 0..10 {
        try hs.Push(try p.Add(i))
    }
    for i in 0..10 {
        if i % 3 == 0 {
            Assert(p.Free(hs[i]))
        }
    }
    var last := -1
    var n := 0
    for (handle, value) in p.Iter() {
        Assert(*value % 3 != 0 && *value > last)
        Assert(*p.Get(handle).Must() == *value)
        last = *value
        n += 1
    }
    Assert(n == 6 && n == p.Len())
}

test "Sweep drops what keep refuses, makes its handles stale, and reuses the slots" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    Assert(p.Sweep(fn(h: Handle[int], x: &int): bool { return false }) == 0)
    var hs := List[Handle[int]].New(sys.arena)
    for i in 0..50 {
        try hs.Push(try p.Add(i))
    }
    Assert(p.Sweep(fn(h: Handle[int], x: &int): bool { return true }) == 0)
    limit := 20
    Assert(p.Sweep(fn(h: Handle[int], x: &int): bool { return *x >= limit }) == 20)
    Assert(p.Len() == 30)
    for i in 0..50 {
        Assert(p.Get(hs[i]).IsSome() == (i >= 20))
        Assert(p.Free(hs[i]) == (i >= 20))
    }
    Assert(p.Len() == 0)
    for i in 0..50 {
        h := try p.Add(100 + i)
        Assert(p.Get(hs[i]).IsNone())
        Assert(*p.Get(h).Must() == 100 + i)
    }
    Assert(p.Sweep(fn(h: Handle[int], x: &int): bool { return false }) == 50 && p.Len() == 0)
}

test "GetPair gives two values mut, and none for equal, stale or out-of-range handles" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    h := try p.Add(1)
    k := try p.Add(2)
    Assert(p.GetPair(h, h).IsNone())
    pr := p.GetPair(h, k).Must()
    *pr.a += 10
    *pr.b += 20
    Assert(*p.Get(h).Must() == 11 && *p.Get(k).Must() == 22)
    Assert(p.Free(k))
    Assert(p.GetPair(h, k).IsNone() && p.GetPair(k, h).IsNone())
    k2 := try p.Add(3)
    Assert(p.GetPair(k, k2).IsNone())
    Assert(p.GetPair(h, k2).IsSome())
    var q := Pool[int].New(sys.arena)
    far := try q.Add(0)
    for _ in 0..40 {
        _ = try q.Add(0)
    }
    last := try q.Add(0)
    Assert(p.GetPair(h, last).IsNone() && p.Get(last).IsNone())
    _ = far
}

test "Pool.GetManyMut3 lends live handles in order and rejects repeats" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    var hs := List[Handle[int]].New(sys.arena)
    for i in 0..5 {
        try hs.Push(try p.Add(i))
    }
    for i in 0..5 {
        for j in 0..5 {
            for k in 0..5 {
                if i == j || j == k || i == k {
                    Assert(p.GetManyMut3(hs[i], hs[j], hs[k]).IsNone())
                    continue
                }
                // These are three distinct live handles.
                r := p.GetManyMut3(hs[i], hs[j], hs[k]).Must()
                *r.a += 10
                *r.b += 20
                *r.c += 30
                for n in 0..5 {
                    delta := if n == i { 10 } else if n == j { 20 } else if n == k { 30 } else { 0 }
                    value := p.GetMut(hs[n]).Must()
                    Assert(*value == n + delta)
                    *value = n
                }
            }
        }
    }
}

test "Pool.GetManyMut3 refuses stale, vacant, foreign and out-of-range handles" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    a := try p.Add(1)
    b := try p.Add(2)
    stale := try p.Add(3)
    var other := Pool[int].New(sys.arena)
    _ = try other.Add(4)
    _ = try other.Add(5)
    foreign := try other.Add(6)
    Assert(p.Free(stale))
    vacant := Handle[int](idx: stale.idx, ver: stale.ver +% 1)
    past_end := Handle[int](idx: 3, ver: a.ver)
    far := Handle[int](idx: 0xFFFFFFFF, ver: a.ver)
    Assert(PoolMatch(&p, vacant))
    for bad in [stale, vacant, foreign, past_end, far] {
        Assert(p.GetManyMut3(bad, a, b).IsNone())
        Assert(p.GetManyMut3(a, bad, b).IsNone())
        Assert(p.GetManyMut3(a, b, bad).IsNone())
    }
    reused := try p.Add(7)
    Assert(reused.Eq(&vacant))
    Assert(p.GetManyMut3(stale, a, b).IsNone())
    Assert(p.GetManyMut3(a, stale, b).IsNone())
    Assert(p.GetManyMut3(a, b, stale).IsNone())
    Assert(p.GetManyMut3(a, b, reused).IsSome())
}

test "Pool GetManyMut lends nested values in handle order and accepts an empty request" (sys: &System) {
    var p := Pool[[2]int].New(sys.arena)
    empty: [0]Handle[[2]int] = []
    Assert(p.GetManyMut(empty).IsSome())
    h0 := try p.Add([10, 11])
    h1 := try p.Add([20, 21])
    h2 := try p.Add([30, 31])
    h3 := try p.Add([40, 41])
    Assert(p.GetManyMut[0]([]).IsSome())
    // These four handles name distinct live values.
    refs := p.GetManyMut([h3, h1, h0, h2]).Must()
    for i in 0..4 {
        (*refs[i])[1] = i
    }
    Assert((*p.Get(h0).Must())[1] == 2 && (*p.Get(h1).Must())[1] == 1)
    Assert((*p.Get(h2).Must())[1] == 3 && (*p.Get(h3).Must())[1] == 0)
    // h2 is still live after those writes.
    one := p.GetManyMut[1]([h2]).Must()
    (*one[0])[0] = 99
    Assert((*p.Get(h2).Must())[0] == 99)
}

test "Pool GetManyMut rejects duplicate, stale, vacant, foreign and out-of-range handles" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    a := try p.Add(1)
    b := try p.Add(2)
    c := try p.Add(3)
    stale := try p.Add(4)
    var other := Pool[int].New(sys.arena)
    foreign := try other.Add(5)
    Assert(p.Free(stale))
    vacant := Handle[int](idx: stale.idx, ver: stale.ver +% 1)
    past_end := Handle[int](idx: 4, ver: a.ver)
    far := Handle[int](idx: 0xFFFFFFFF, ver: a.ver)
    Assert(PoolMatch(&p, vacant))
    Assert(p.GetManyMut([foreign, b, c]).IsNone())
    for bad in [stale, vacant, past_end, far] {
        for i in 0..4 {
            var hs := [a, b, c, bad]
            hs.Swap(i, 3)
            Assert(p.GetManyMut(hs).IsNone())
        }
    }
    reused := try p.Add(5)
    Assert(reused.Eq(&vacant))
    live := [a, b, c, reused]
    for i in 0..4 {
        for j in i + 1..4 {
            var hs := live
            hs[j] = hs[i]
            Assert(p.GetManyMut(hs).IsNone())
        }
    }
    Assert(p.GetManyMut([a, b, c, stale]).IsNone())
    Assert(p.GetManyMut([a, b, stale, reused]).IsNone())
    Assert(p.GetManyMut(live).IsSome())
}

test "another pool's handle at the same slot is refused" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    var q := Pool[int].New(sys.arena)
    hp := try p.Add(1)
    hq := try q.Add(2)
    Assert(!hp.Eq(&hq))
    Assert(p.Get(hq).IsNone() && q.Get(hp).IsNone())
    Assert(!p.Free(hq) && !q.Free(hp))
}

// TpOrder adds 0 to 11 to a fresh pool, keys a Map by their handles, and
// returns the values in the map's iteration order as base-16 digits.
TpOrder(a: &Arena): OutOfMemory!u64 {
    var p := Pool[int].New(a)
    var m := Map[Handle[int], int].New(a)
    for i in 0..12 {
        try m.Set(try p.Add(i), i)
    }
    var order: u64 = 0
    for e in m.Iter() {
        order = order << 4 | Cast[u64](*e.value)
    }
    return order
}

test "a handle-keyed map iterates in the same order whatever pools were made before" (sys: &System) {
    first := try TpOrder(sys.arena)
    _ = Pool[int].New(sys.arena)
    second := try TpOrder(sys.arena)
    _ = Pool[int].New(sys.arena)
    _ = Pool[int].New(sys.arena)
    third := try TpOrder(sys.arena)
    Assert(second == first && third == first)
}
