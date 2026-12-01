// Why: Pool.IterMut, typed Handle[T], and HeapPool[T] must preserve handle
// safety, avoid leaking outgrown slot buffers, and support linear values cleanly
// across Take, Replace, FreeWith, GetPair, Sweep, SweepWith, FreeEmpty and FreeEach.
// What: unit tests for Pool.IterMut, phantom-typed Handle[T], and HeapPool[T].
// How: uses Counting allocators to verify zero leaks and immediate buffer freeing,
// Failing allocators for OOM safety, and linear structs for resource accounting.

linear struct HpToken {
    id: int
    closed: &Cell[int]
}

HpClose(t: HpToken) {
    HpToken(id, closed) := t
    _ = id
    closed.Store(closed.Load() + 1)
}

HpAddMust(hp: mut HeapPool[HpToken], a: &Alloc, id: int, closed: &Cell[int]): OutOfMemory!Handle[HpToken] {
    t := HpToken(id: id, closed: closed)
    onerr HpClose(t)
    return try hp.Add(a, t)
}

test "Pool.IterMut yields handles and disjoint mut values" (sys: &System) {
    var p := Pool[int].New(sys.arena)
    Assert(p.IterMut().Next().IsNone())

    var hs := List[Handle[int]].New(sys.arena)
    for i in 0..10 {
        try hs.Push(try p.Add(i * 10))
    }
    Assert(p.Free(hs[2]))
    Assert(p.Free(hs[5]))
    Assert(p.Free(hs[9]))

    var count := 0
    for (handle: h, value: v) in p.IterMut() {
        *v += int(h.idx) + 1
        count += 1
    }
    Assert(count == p.Len() && count == 7)
    Assert(*p.Get(hs[0]).Must() == 1)
    Assert(*p.Get(hs[3]).Must() == 34)
    Assert(p.Get(hs[5]).IsNone())

    // Disjoint mut values handed out across consecutive Next() calls can coexist.
    var it := p.IterMut()
    first := it.Next().Must()
    second := it.Next().Must()
    fh := first.handle
    *first.value += *second.value
    Assert(*p.Get(fh).Must() == 1 + 12)
}

test "HeapPool frees outgrown backing arrays immediately under Counting" (sys: &System) {
    var c := Counting.New(sys.heap.Alloc())
    a := c.Alloc()
    var hp := HeapPool[i64].New(a)
    onerr hp.Free(a)

    var hs := List[Handle[i64]].New(sys.arena)
    for i in 0..65 {
        try hs.Push(try hp.Add(a, i64(i)))
    }
    // Initial cap 8 -> 16 -> 32 -> 64 -> 128: live count must stay 1 buffer.
    bytes_now := c.Bytes()
    Assert(c.Live() == 1 && bytes_now > 0)

    // Pop half and grow with another batch: LIFO freelist reuses without growing past 128.
    for i in 0..40 {
        Assert(hp.Remove(hs[i]))
        Assert(hp.Get(hs[i]).IsNone())
    }
    for i in 0..40 {
        _ = try hp.Add(a, i64(1000 + i))
    }
    Assert(c.Live() == 1 && c.Bytes() == bytes_now)
    Assert(hp.Len() == 65)

    // One more growth from 128 -> 256 frees the 128-slot buffer immediately.
    for i in 65..130 {
        _ = try hp.Add(a, i64(i))
    }
    Assert(c.Live() == 1 && c.Bytes() == bytes_now * 2)

    hp.Free(a)
    Assert(c.Live() == 0 && c.Bytes() == 0)
}

test "HeapPool supports linear T via Take, Replace, FreeWith, SweepWith, FreeEach, FreeEmpty" (sys: &System) {
    closed := Cell[int].New(0)
    a := sys.heap.Alloc()
    var hp := HeapPool[HpToken].New(a)
    onerr hp.FreeEach(a, fn(t: HpToken) { HpClose(t) })

    h1 := try HpAddMust(mut hp, a, 1, &closed)
    h2 := try HpAddMust(mut hp, a, 2, &closed)
    h3 := try HpAddMust(mut hp, a, 3, &closed)
    Assert(hp.Len() == 3)

    // Mutate in place via GetMut and GetPair and IterMut.
    hp.GetMut(h1).Must().id = 10
    if pr := hp.GetPair(h1, h2) {
        pr.a.id += 100
        pr.b.id += 200
    }
    Assert(hp.GetPair(h1, h1).IsNone())
    for (handle: h, value: tok) in hp.IterMut() {
        _ = h
        tok.id += 1
    }
    Assert(hp.Get(h1).Must().id == 111)
    Assert(hp.Get(h2).Must().id == 203)
    Assert(hp.Get(h3).Must().id == 4)

    // Take removes and returns linear value cleanly.
    t2 := hp.Take(h2).Must()
    if stale := hp.Take(h2) {
        HpClose(stale)
        Assert(false)
    }
    Assert(t2.id == 203)
    HpClose(t2)
    Assert(closed.Load() == 1)

    // Replace on live handle returns old; on stale handle returns the input unchanged.
    (ok: ok1, value: old1) := hp.Replace(h1, HpToken(id: 99, closed: &closed))
    Assert(ok1 && old1.id == 111)
    HpClose(old1)
    (ok: ok_stale, value: ret_stale) := hp.Replace(h2, HpToken(id: 777, closed: &closed))
    Assert(!ok_stale && ret_stale.id == 777)
    HpClose(ret_stale)
    Assert(closed.Load() == 3)

    // FreeWith consumes a single slot via callback.
    Assert(hp.FreeWith(h3, fn(t: HpToken) { HpClose(t) }))
    Assert(!hp.FreeWith(h3, fn(t: HpToken) { HpClose(t) }))
    Assert(closed.Load() == 4)
    Assert(hp.Len() == 1)

    // SweepWith keeps matching handles and passes dropped ones to release.
    h4 := try HpAddMust(mut hp, a, 50, &closed)
    removed := hp.SweepWith(
        fn(h: Handle[HpToken], t: &HpToken): bool {
            _ = h
            return t.id > 60
        },
        fn(t: HpToken) { HpClose(t) },
    )
    Assert(removed == 1 && hp.Len() == 1 && hp.Get(h4).IsNone())
    Assert(closed.Load() == 5)

    // Foreign pool handle is refused.
    var other := HeapPool[HpToken].New(a)
    Assert(other.Get(h1).IsNone())
    other.FreeEmpty(a)

    // FreeEach drains remaining live slots.
    hp.FreeEach(a, fn(t: HpToken) { HpClose(t) })
    Assert(closed.Load() == 6)
}

test "HeapPool deep Free and OOM preserve resources" (sys: &System) {
    var c := Counting.New(sys.heap.Alloc())
    a := c.Alloc()
    var hp := HeapPool[HeapText].New(a)
    onerr hp.Free(a)
    for _ in 0..12 {
        var t := HeapText.New(a)
        onerr t.Free(a)
        try t.Set(a, "hello")
        _ = try hp.Add(a, t)
    }
    Assert(hp.Len() == 12 && c.Live() > 0)
    hp.Free(a)
    Assert(c.Live() == 0)

    // OOM leaves linear value unconsumed and pool intact.
    closed := Cell[int].New(0)
    var f := Failing.NewFrom(a, 1)
    var hp2 := HeapPool[HpToken].New(f.Alloc())
    onerr hp2.FreeEach(f.Alloc(), fn(t: HpToken) { HpClose(t) })
    for _ in 0..8 {
        _ = try HpAddMust(mut hp2, f.Alloc(), 1, &closed)
    }
    tok := HpToken(id: 99, closed: &closed)
    var failed := false
    _ = hp2.Add(f.Alloc(), tok) else {
        failed = true
        HpClose(tok)
        Handle[HpToken](idx: 0, ver: 0)
    }
    Assert(failed && closed.Load() == 1 && hp2.Len() == 8)
    hp2.FreeEach(f.Alloc(), fn(t: HpToken) { HpClose(t) })
    Assert(closed.Load() == 9 && c.Live() == 0)
}

test "HeapPool Sweep drops non-linear values and frees slots" (sys: &System) {
    a := sys.heap.Alloc()
    var hp := HeapPool[int].New(a)
    onerr hp.Free(a)
    var hs := List[Handle[int]].New(sys.arena)
    for i in 0..30 {
        try hs.Push(try hp.Add(a, i))
    }
    dropped := hp.Sweep(fn(h: Handle[int], v: &int): bool {
        _ = h
        return *v % 2 == 0
    })
    Assert(dropped == 15 && hp.Len() == 15)
    for i in 0..30 {
        Assert(hp.Get(hs[i]).IsSome() == (i % 2 == 0))
    }
    var sum := 0
    for (handle: h, value: v) in hp.Iter() {
        _ = h
        sum += *v
    }
    hp.Free(a)
    Assert(sum == 15 * 14)
}
