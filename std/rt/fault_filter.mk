// Why: runtime.AddFaultFilter and runtime.RemoveFaultFilter need a dynamic,
// wait-free-read fault filter table with safe memory reclamation while fault
// and signal handlers inspect filters concurrently.
//
// What: FilterLease, FilterAdd, FilterRemove, FilterLeaseBegin, FilterLeaseEnd,
// FilterSnapLen and FilterSnapFn.
//
// How: Add and Remove serialize under FilterReg.mu (spinlock in std.rt) and
// publish immutable copy-on-write OS-page slabs to FilterReg.cur. Handlers
// acquire a lock-free hazard pointer in FilterReg.hazards before dereferencing
// a slab, and writers release unpinned retired slabs back to std.sys.

import std.raw
import std.sys

const SnapHdrBytes: int = 32
const EntryBytes: int = 16
const HazardSlots: int = 128

struct FilterSnapHdr {
    len: int
    cap: int
    bytes: int
    next: uint
}

struct FilterEntry {
    id: u64
    f: u64
}

struct FilterRegistry {
    mu: raw.Atomic[u32]
    cur: raw.Atomic[uint]
    hooked: raw.Atomic[u64]
    next_id: raw.Atomic[u64]
    retired: raw.Atomic[uint]
    hazards: [128]u64
}

var FilterReg: FilterRegistry = FilterRegistry(
    mu: raw.Atomic[u32].New(0),
    cur: raw.Atomic[uint].New(0),
    hooked: raw.Atomic[u64].New(0),
    next_id: raw.Atomic[u64].New(1),
    retired: raw.Atomic[uint].New(0),
    hazards: [0; 128],
)

/// Active lease on a snapshot of registered fault filters.
export struct FilterLease {
    export snap: uint
    export slot: int
}

HazardWord(k: int): &raw.Atomic[uint] {
    unsafe "FilterReg is static; hazards elements have raw.Atomic[uint]'s layout" {
        return &*raw.PtrCast[u64, raw.Atomic[uint]](raw.Of(&FilterReg.hazards[k]))
    }
}

EntryPtr(snap: uint, i: int): *FilterEntry {
    unsafe "snap points to a FilterSnapHdr slab with entries following the 32-byte header" {
        return raw.PtrCast[u8, FilterEntry](raw.FromAddr[u8](snap + Trunc[uint](SnapHdrBytes + i * EntryBytes)))
    }
}

SnapLenRaw(snap: uint): int {
    unsafe "snap points to a live FilterSnapHdr slab" {
        return (*raw.PtrCast[u8, FilterSnapHdr](raw.FromAddr[u8](snap))).len
    }
}

AllocSnap(need: int): uint {
    pg := sys.PageSize()
    var bytes := pg
    for (bytes - SnapHdrBytes) / EntryBytes < need {
        if bytes > (1 << 30) {
            return 0
        }
        bytes *= 2
    }
    p := sys.Reserve(bytes, pg)
    if raw.IsNull(p) {
        return 0
    }
    if !sys.Commit(p, bytes) {
        sys.Release(p, bytes)
        return 0
    }
    addr := raw.Addr(p)
    unsafe "p is a freshly committed slab of bytes bytes" {
        h := raw.PtrCast[u8, FilterSnapHdr](p)
        (*h).len = 0
        (*h).cap = (bytes - SnapHdrBytes) / EntryBytes
        (*h).bytes = bytes
        (*h).next = 0
    }
    return addr
}

SnapPinned(addr: uint): bool {
    for k in 0..HazardSlots {
        // Edge: seq_cst; pairs with FilterLeaseBegin's Store of the snapshot
        // address followed by its validation load of FilterReg.cur.
        if HazardWord(k).Load() == addr {
            return true
        }
    }
    return false
}

RetireAndReclaim(old: uint) {
    if old != 0 {
        unsafe "old is an owned retired FilterSnapHdr slab under FilterReg.mu" {
            h := raw.PtrCast[u8, FilterSnapHdr](raw.FromAddr[u8](old))
            // Edge: sole writer under FilterReg.mu; retired list tracks unpinned snapshots.
            (*h).next = FilterReg.retired.Load()
            FilterReg.retired.Store(old)
        }
    }
    var prev: uint = 0
    // Edge: sole writer under FilterReg.mu scans retired slabs against hazard slots.
    var cur := FilterReg.retired.Load()
    for cur != 0 {
        var nxt: uint = 0
        var sz: int = 0
        unsafe "cur is an owned retired FilterSnapHdr slab under FilterReg.mu" {
            h := raw.PtrCast[u8, FilterSnapHdr](raw.FromAddr[u8](cur))
            nxt = (*h).next
            sz = (*h).bytes
        }
        if !SnapPinned(cur) {
            if prev == 0 {
                // Edge: sole writer under FilterReg.mu unlinks reclaimed slab head.
                FilterReg.retired.Store(nxt)
            } else {
                unsafe "prev is a retired FilterSnapHdr slab under FilterReg.mu" {
                    ph := raw.PtrCast[u8, FilterSnapHdr](raw.FromAddr[u8](prev))
                    (*ph).next = nxt
                }
            }
            unsafe "cur is an owned unpinned slab of sz bytes to release" {
                sys.Release(raw.FromAddr[u8](cur), sz)
            }
        } else {
            prev = cur
        }
        cur = nxt
    }
}

/// FilterAdd appends f_word to the fault filter table, installing hook on the
/// first registration, and returns the non-zero registration id (0 on OOM).
export FilterAdd(f_word: u64, hook: fn(*u8, u32, uint, uint): bool): u64 {
    Lock(&FilterReg.mu)
    defer Unlock(&FilterReg.mu)
    // Edge: under FilterReg.mu; installs process fault hook once on first filter.
    if FilterReg.hooked.Load() == 0 {
        sys.FaultFilterHook(hook)
        FilterReg.hooked.Store(1)
    }
    // Edge: under FilterReg.mu; reads current published snapshot to copy entries.
    old := FilterReg.cur.Load()
    old_len := if old == 0 { 0 } else { SnapLenRaw(old) }
    need := old_len + 1
    nw := AllocSnap(need)
    if nw == 0 {
        RetireAndReclaim(0)
        return 0
    }
    // Edge: under FilterReg.mu; monotonic non-zero registration id generator.
    id := FilterReg.next_id.Add(1)
    unsafe "old (if non-zero) and nw are valid FilterSnapHdr slabs owned or published under mu" {
        for i in 0..old_len {
            e := raw.Read(EntryPtr(old, i))
            raw.Write(EntryPtr(nw, i), e)
        }
        raw.Write(EntryPtr(nw, old_len), FilterEntry(id: id, f: f_word))
        (*raw.PtrCast[u8, FilterSnapHdr](raw.FromAddr[u8](nw))).len = need
    }
    // Edge: seq_cst; publishes the fully initialized slab to fault handlers.
    FilterReg.cur.Store(nw)
    RetireAndReclaim(old)
    return id
}

/// FilterRemove removes the filter identified by id, preserving order of all
/// other filters; idempotent no-op when id is unknown or already removed.
export FilterRemove(id: u64) {
    FilterRemoveWith(id, AllocSnap)
}

// FilterRemoveWith is FilterRemove taking its slabs from alloc, which
// returns 0 when no slab can be had.
FilterRemoveWith(id: u64, alloc: fn(int): uint) {
    if id == 0 {
        return
    }
    Lock(&FilterReg.mu)
    defer Unlock(&FilterReg.mu)
    // Edge: under FilterReg.mu; reads current snapshot for entry removal.
    old := FilterReg.cur.Load()
    if old == 0 {
        RetireAndReclaim(0)
        return
    }
    old_len := SnapLenRaw(old)
    var found: int = -1
    unsafe "old is pinned by FilterReg.cur until published below under mu" {
        for i in 0..old_len {
            if raw.Read(EntryPtr(old, i)).id == id {
                found = i
                break
            }
        }
    }
    if found < 0 {
        RetireAndReclaim(0)
        return
    }
    new_len := old_len - 1
    if new_len == 0 {
        // Edge: seq_cst; clears active snapshot before retiring old.
        FilterReg.cur.Store(0)
        RetireAndReclaim(old)
        return
    }
    RetireAndReclaim(0)
    nw := alloc(new_len)
    if nw == 0 {
        return
    }
    unsafe "old and nw are valid FilterSnapHdr slabs under mu" {
        var dst: int = 0
        for i in 0..old_len {
            if i != found {
                raw.Write(EntryPtr(nw, dst), raw.Read(EntryPtr(old, i)))
                dst += 1
            }
        }
        (*raw.PtrCast[u8, FilterSnapHdr](raw.FromAddr[u8](nw))).len = new_len
    }
    // Edge: seq_cst; publishes updated snapshot before retiring old.
    FilterReg.cur.Store(nw)
    RetireAndReclaim(old)
}

/// FilterLeaseBegin acquires a hazard-pointer lease on the current filter
/// snapshot for a fault handler without locking or allocating.
export FilterLeaseBegin(): FilterLease {
    if FilterReg.cur.Load() == 0 {
        return FilterLease(snap: 0, slot: -1)
    }
    var slot: int = -1
    for slot < 0 {
        for k in 0..HazardSlots {
            // Edge: seq_cst; claims hazard slot k with sentinel 1.
            if HazardWord(k).Load() == 0 && HazardWord(k).Cas(0, 1) {
                slot = k
                break
            }
        }
        if slot < 0 {
            sys.ThreadYield()
        }
    }
    for {
        // Edge: seq_cst; reads published filter snapshot before pinning hazard slot.
        snap := FilterReg.cur.Load()
        if snap == 0 {
            HazardWord(slot).Store(0)
            return FilterLease(snap: 0, slot: -1)
        }
        // Edge: seq_cst; publishes snap to RetireAndReclaim before validating
        // FilterReg.cur.
        HazardWord(slot).Store(snap)
        if FilterReg.cur.Load() == snap {
            return FilterLease(snap: snap, slot: slot)
        }
    }
}

/// FilterLeaseEnd releases a hazard-pointer slot acquired by FilterLeaseBegin.
export FilterLeaseEnd(slot: int) {
    if slot >= 0 {
        // Edge: seq_cst; makes the slot free and releases the slab pin.
        HazardWord(slot).Store(0)
    }
}

/// FilterSnapLen is the number of active filters in a leased snapshot.
export FilterSnapLen(snap: uint): int {
    return if snap == 0 { 0 } else { SnapLenRaw(snap) }
}

/// FilterSnapFn is the function pointer word at index i in a leased snapshot.
export FilterSnapFn(snap: uint, i: int): u64 {
    unsafe "snap is a leased FilterSnapHdr slab with i within 0..len" {
        return raw.Read(EntryPtr(snap, i)).f
    }
}
