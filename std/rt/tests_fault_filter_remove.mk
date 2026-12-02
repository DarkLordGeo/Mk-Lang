// Why: removing a fault filter must take effect even when no new snapshot
// slab can be allocated, and handlers that lease a snapshot must see one
// fixed list of filters for the whole lease.
//
// What: the RT-FaultFilter-* blocks over std/rt/fault_filter.mk: removal
// with every slab allocation failing, a lease taken before such a removal,
// and adds and removals after it.
//
// How: FilterRemoveWith is given an allocator that always fails; the filter
// words a lease sees are read back through FilterLeaseBegin, FilterSnapLen
// and FilterSnapFn, as std.runtime's fault hook reads them.

// FfHook is the fault hook FilterAdd installs; it handles no fault.
FfHook(os: *u8, kind: u32, addr: uint, pc: uint): bool {
    return false
}

// FfNoSlab is an allocator with nothing left.
FfNoSlab(need: int): uint {
    return 0
}

// FfAdd registers the filter word w.
FfAdd(w: u64): u64 {
    id := FilterAdd(w, FfHook)
    Assert(id != 0)
    return id
}

// FfRemoveNoMemory removes id with every slab allocation failing.
FfRemoveNoMemory(id: u64) {
    FilterRemoveWith(id, FfNoSlab)
}

// FfLeased is the filter words lease l sees, packed one per byte (each word
// is below 256), first filter lowest.
FfLeased(l: &FilterLease): u64 {
    n := FilterSnapLen(l.snap)
    Assert(n <= 8)
    var out: u64 = 0
    for i in 0..n {
        w := FilterSnapFn(l.snap, i)
        Assert(w != 0 && w < 256)
        out |= w << (8 * Trunc[u64](i))
    }
    return out
}

// FfNow is the filter words a lease taken now sees.
FfNow(): u64 {
    l := FilterLeaseBegin()
    out := FfLeased(&l)
    FilterLeaseEnd(l.slot)
    return out
}

test "RT-FaultFilter-RemoveOom a filter removed with no slab to spare is gone" {
    a := FfAdd(0x11)
    b := FfAdd(0x22)
    c := FfAdd(0x33)
    Assert(FfNow() == 0x33_22_11)
    FfRemoveNoMemory(b)
    Assert(FfNow() == 0x33_11)
    // Removing it again changes nothing.
    FfRemoveNoMemory(b)
    FilterRemove(b)
    Assert(FfNow() == 0x33_11)
    // An add copies only the filters still registered.
    d := FfAdd(0x44)
    Assert(FfNow() == 0x44_33_11)
    FfRemoveNoMemory(a)
    Assert(FfNow() == 0x44_33)
    FfRemoveNoMemory(d)
    Assert(FfNow() == 0x33)
    // The last filter goes without a slab.
    FfRemoveNoMemory(c)
    l := FilterLeaseBegin()
    Assert(l.snap == 0 && l.slot == -1)
}

test "RT-FaultFilter-LeaseView a lease keeps its filters through a removal with no slab" {
    a := FfAdd(0x11)
    b := FfAdd(0x22)
    c := FfAdd(0x33)
    l := FilterLeaseBegin()
    Assert(FfLeased(&l) == 0x33_22_11)
    FfRemoveNoMemory(b)
    // The lease taken before the removal still sees all three, in order.
    Assert(FfLeased(&l) == 0x33_22_11)
    // A lease taken after it does not see b.
    Assert(FfNow() == 0x33_11)
    FfRemoveNoMemory(a)
    Assert(FfLeased(&l) == 0x33_22_11)
    Assert(FfNow() == 0x33)
    FilterLeaseEnd(l.slot)
    // A removal that can allocate drops the tombstones with it.
    e := FfAdd(0x55)
    FilterRemove(c)
    Assert(FfNow() == 0x55)
    FilterRemove(e)
    Assert(FfNow() == 0)
}
