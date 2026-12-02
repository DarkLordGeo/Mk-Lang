// Why: removing a fault filter must take effect even when no new snapshot
// slab can be allocated, and handlers that lease a snapshot must see one
// fixed list of filters for the whole lease.
//
// What: the RT-FaultFilter-* blocks over std/rt/fault_filter.mk: removal
// with every slab allocation failing, a lease taken before such a removal,
// adds and removals after it, and a reader thread leasing while they run.
//
// How: FilterRemoveWith is given an allocator that always fails; the filter
// words a lease sees are read back through FilterLeaseBegin, FilterSnapLen
// and FilterSnapFn, as std.runtime's fault hook reads them.

import std.core
import std.raw
import std.sys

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

// The concurrent block's reader: FfStop ends it, FfLeases counts its
// leases, FfDone is set when it has returned.
var FfStop: raw.Atomic[u32] = raw.Atomic[u32].New(0)
var FfLeases: raw.Atomic[u64] = raw.Atomic[u64].New(0)
var FfDone: raw.Atomic[u32] = raw.Atomic[u32].New(0)

// FfReader leases without pause and checks each lease's list: every word
// non-zero and each above the one before, as the words were added.
FfReader(p: *u8) {
    for FfStop.Load() == 0 {
        l := FilterLeaseBegin()
        n := FilterSnapLen(l.snap)
        var last: u64 = 0
        for i in 0..n {
            w := FilterSnapFn(l.snap, i)
            Assert(w > last)
            last = w
        }
        Assert(FilterSnapFn(l.snap, n) == 0)
        FilterLeaseEnd(l.slot)
        _ = FfLeases.Add(1)
    }
    FfDone.Store(1)
}

// FfStart starts FfReader's thread (a test block's sys names its System).
FfStart() {
    unsafe "the thread reads only globals and the filter table" {
        Assert(sys.ThreadStart(FfReader, raw.Null[u8](), 1 << 20).err == core.SysErr.None)
    }
}

// FfFinish stops the reader and waits until it has returned.
FfFinish() {
    FfStop.Store(1)
    for FfDone.Load() == 0 {
        sys.ThreadYield()
    }
    Assert(FfLeases.Load() > 0)
}

test "RT-FaultFilter-Concurrent leases see whole lists while removals tombstone in place" {
    FfStart()
    var w: u64 = 1
    var ids: [8]u64 = [0; 8]
    for round in 0..500 {
        for k in 0..8 {
            ids[k] = FfAdd(w)
            w += 1
        }
        // Seven removals in place, each a new epoch of the same slab, in an
        // order that is not the registration order; FilterRemove takes the
        // last, which clears the table.
        for k in 0..7 {
            FfRemoveNoMemory(ids[(k * 3 + round) % 8])
        }
        FilterRemove(ids[(21 + round) % 8])
    }
    FfFinish()
}
