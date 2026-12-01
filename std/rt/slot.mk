// Why: Mk has no thread-local storage, yet runtime code must find the task
// it runs in from anywhere, cheaply, including when a task runs on a
// registered custom JIT or fiber stack.
//
// What: SlotHeader (the 128 bytes below a slot's top), the region table,
// the lookups SlotTop, SlotOf, CurrentSlot, SlotBase and RegionWordsOf,
// per-OS-thread active carrier tracking, and external stack registration.
//
// How: every task stack is a slot of one of the reserved regions, so the
// running task is found from the stack pointer: a compare and a shift per
// region give the slot's top, and the header sits below it. When SP lies
// outside all task slots and carrier system stacks, CurrentSlot falls back
// to the active carrier bound to the current OS thread.

import std.core
import std.raw
import std.sys

/// A task slot's header, the 128 bytes below the slot's top. Its task owns
/// it while it runs; the region's free stacks own it while it is free.
export struct SlotHeader {
    /// The index of the carrier running the task, or NoCarrier; picks the
    /// heap magazine.
    export carrier: u16
    /// ClassDefault or ClassLarge.
    export class: u8
    /// 1 free, 2 in use by a task.
    export state: u8
    /// 1 while the task runs an extern call on its carrier's system stack.
    export in_c: u8
    // unready is 1 on a cold Linux slot whose read-write step failed after
    // the trim (TrimOne): TakeSlot makes it read-write before handing it
    // out. Under the region lock while cold.
    unready: u8
    /// The pages committed at the slot's top (Windows), which a trim gives
    /// back down to one.
    export committed_pages: u16
    /// The task's id (NextTaskId); 1 is Main.
    export id: u64
    /// The rows of the error-return trace in use, at most 12 (trace.mk).
    export trace_n: u32
    /// The trace rows that did not fit.
    export trace_dropped: u32
    /// The trace's sites, oldest first.
    export trace: [12]*Site
    /// The next slot on the region's free or cold stack.
    export next_free: *SlotHeader
}

/// NoCarrier is SlotHeader.carrier while no carrier runs the task.
export const NoCarrier: u16 = 0xFFFF
/// HeaderBytes is the size of a SlotHeader at a slot's top.
export const HeaderBytes: int = 128

// The region bounds, written once by RegionsInit before any task exists;
// atomics so a fault handler on any thread reads them without a lock.
struct RegionWords {
    base: raw.Atomic[u64]
    size: raw.Atomic[u64]
    shift: raw.Atomic[u64]
    // next is the class of the next StackSize.Bytes region in the list
    // RegionTable.lazy heads, 0 at its end.
    next: raw.Atomic[u64]
}

struct RegionTable {
    r: [16]RegionWords
    // lazy is the class of the newest StackSize.Bytes region, the head of
    // their list (each region's next), 0 while none has one (EnsureRegion).
    lazy: raw.Atomic[u32]
    // top_fn and base_fn hold SlotTopLazy's and SlotBaseLazy's fn values
    // once lazy is set (EnsureRegion), 0 before: SlotTop and SlotBase call
    // them through these words, so no caller inlines the list walk (hello's
    // size budget: SlotTop is inlined into the fault and heap paths).
    top_fn: raw.Atomic[u64]
    base_fn: raw.Atomic[u64]
}

var Regions: RegionTable = RegionTable(r: [
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0)),
    RegionWords(base: raw.Atomic[u64].New(0), size: raw.Atomic[u64].New(0), shift: raw.Atomic[u64].New(0), next: raw.Atomic[u64].New(0))], lazy: raw.Atomic[u32].New(0), top_fn: raw.Atomic[u64].New(0),
    base_fn: raw.Atomic[u64].New(0))

/// SlotTop is the top of the slot holding a, or 0 when a is in no slot. Two
/// unsigned compares and a shift per region.
/// Allocates nothing.
export SlotTop(a: uint): uint {
    for i in 0..2 {
        // Edge: RegionReserve stores shift and size before base; base 0 means no
        // region, so a nonzero base comes with its size and shift.
        base := Trunc[uint](Regions.r[i].base.Load())
        size := Trunc[uint](Regions.r[i].size.Load())
        off := a -% base
        if base != 0 && off < size {
            shift := Trunc[uint](Regions.r[i].shift.Load())
            return base + (((off >> shift) + 1) << shift)
        }
    }
    // Edge: EnsureRegion stores the word after the list it walks.
    var w := Regions.top_fn.Load()
    if w != 0 {
        unsafe "the word holds SlotTopLazy's fn value (EnsureRegion)" {
            f := raw.Read(raw.PtrCast[u64, fn(uint): uint](raw.OfMut(mut w)))
            return f(a)
        }
    }
    return 0
}

// SlotTopLazy is SlotTop over StackSize.Bytes's classes, by their list
// (EnsureRegion pushes each class it reserves): a chain, not a loop over
// every class, so no compiler unrolls it into every program's code
// (hello's size budget).
SlotTopLazy(a: uint): uint {
    // Edge: EnsureRegion stores a class's words and next before the head
    // that names it, so a class read from the list comes with its words.
    var i := Trunc[int](Regions.lazy.Load())
    for i != 0 {
        base := Trunc[uint](Regions.r[i].base.Load())
        size := Trunc[uint](Regions.r[i].size.Load())
        off := a -% base
        if off < size {
            shift := Trunc[uint](Regions.r[i].shift.Load())
            return base + (((off >> shift) + 1) << shift)
        }
        // Edge: as the loads above; EnsureRegion stores next before the head.
        i = Trunc[int](Regions.r[i].next.Load())
    }
    return 0
}

/// RegionWordsOf is region i's (0 or 1) base, size and slot shift, as SlotTop
/// reads them (base 0: no region), for std.core's chain check
/// (core.ChainInit). O(1); allocates nothing.
export RegionWordsOf(i: int): core.ChainRegion {
    // Edge: as SlotTop's loads; called after RegionsInit, before any task.
    return core.ChainRegion(base: Regions.r[i].base.Load(), size: Regions.r[i].size.Load(),
        shift: Regions.r[i].shift.Load())
}

/// SlotOf is the header of the slot holding p, or null.
/// O(1), as SlotTop; allocates nothing.
export SlotOf(p: *u8): *SlotHeader {
    top := SlotTop(raw.Addr(p))
    unsafe "a header address inside a reserved region, or null" {
        if top == 0 {
            return raw.Null[SlotHeader]()
        }
        return raw.FromAddr[SlotHeader](top - Trunc[uint](HeaderBytes))
    }
}

/// CurrentSlot is the running task's header, resolving through the calling OS
/// thread's active carrier when running off a task slot on a custom
/// external stack, or null on a carrier's system stack, before Start, or
/// on a foreign thread.
/// O(1) on task stacks; bounded carrier scan off-slot; allocates nothing.
export CurrentSlot(): *SlotHeader {
    sp := StackPointer()
    top := SlotTop(sp)
    unsafe "a header address inside a reserved region, or null" {
        if top != 0 {
            return raw.FromAddr[SlotHeader](top - Trunc[uint](HeaderBytes))
        }
        // Edge: relaxed hint; BindCarrierThread raises CarrierSlots.max via Cas before binding carriers.
        if CarrierSlots.max.LoadOrd(0) <= 0 {
            return raw.Null[SlotHeader]()
        }
        h := ActiveCarrierSlot()
        if raw.IsNull(h) || (*h).in_c != 0 {
            return raw.Null[SlotHeader]()
        }
        if SysStackOf(sp) >= 0 {
            return raw.Null[SlotHeader]()
        }
        ext := ExtLookup(raw.Addr(h))
        if ext.active && ext.lo != 0 && (sp < ext.lo || sp >= ext.hi) {
            return raw.Null[SlotHeader]()
        }
        return h
    }
}

const MaxActiveCarriers: int = 256
const ExtTableCap: int = 512
const ExtTableMask: int = 511

struct CarrierSlotTable {
    tids: [MaxActiveCarriers]u64
    slots: [MaxActiveCarriers]uint
    max: raw.Atomic[i32]
}

var CarrierSlots: CarrierSlotTable = CarrierSlotTable(
    tids: [0; MaxActiveCarriers],
    slots: [0; MaxActiveCarriers],
    max: raw.Atomic[i32].New(0),
)

struct ExtStackTable {
    slots: [ExtTableCap]uint
    lo: [ExtTableCap]uint
    hi: [ExtTableCap]uint
    depth: [ExtTableCap]u32
    lock: raw.Atomic[u32]
    count: raw.Atomic[i32]
}

var ExtTable: ExtStackTable = ExtStackTable(
    slots: [0; ExtTableCap],
    lo: [0; ExtTableCap],
    hi: [0; ExtTableCap],
    depth: [0; ExtTableCap],
    lock: raw.Atomic[u32].New(0),
    count: raw.Atomic[i32].New(0),
)

AtomicU64At(p: *u64): *raw.Atomic[u64] {
    unsafe "p points into a word-aligned global atomic slot" {
        return raw.PtrCast[u64, raw.Atomic[u64]](p)
    }
}

AtomicUintAt(p: *uint): *raw.Atomic[uint] {
    unsafe "p points into a word-aligned global atomic slot" {
        return raw.PtrCast[uint, raw.Atomic[uint]](p)
    }
}

/// BindCarrierThread binds the calling OS thread to carrier index i so
/// off-slot runtime lookups resolve this carrier's running task.
/// O(1); allocates nothing.
export BindCarrierThread(i: int) {
    if i < 0 || i >= MaxActiveCarriers {
        return
    }
    me := sys.ThreadId() +% 1
    unsafe "CarrierSlots entry i belongs to the starting carrier thread" {
        (*AtomicUintAt(raw.Of(&CarrierSlots.slots[i]))).StoreOrd(0, 0)
        // Edge: release-publish tid + 1 after clearing slots[i] so any reader on
        // this OS thread observes a clean initial carrier slot.
        (*AtomicU64At(raw.Of(&CarrierSlots.tids[i]))).StoreOrd(me, 2)
    }
    need := Trunc[i32](i + 1)
    for {
        // Edge: seq_cst Cas publishes higher CarrierSlots.max after tids[i] release store.
        cur := CarrierSlots.max.LoadOrd(0)
        if cur >= need {
            break
        }
        if CarrierSlots.max.Cas(cur, need) {
            break
        }
    }
}

/// UnbindCarrierThread clears carrier i's OS thread binding when its
/// thread exits. O(1); allocates nothing.
export UnbindCarrierThread(i: int) {
    if i < 0 || i >= MaxActiveCarriers {
        return
    }
    unsafe "CarrierSlots entry i belongs to the exiting carrier thread" {
        (*AtomicUintAt(raw.Of(&CarrierSlots.slots[i]))).StoreOrd(0, 0)
        // Edge: release-clear tid before the carrier thread finishes or is joined.
        (*AtomicU64At(raw.Of(&CarrierSlots.tids[i]))).StoreOrd(0, 2)
    }
}

/// SetCarrierSlot records h (or null in the scheduler loop) as the task
/// header currently executing on carrier i's OS thread.
/// O(1); allocates nothing.
export SetCarrierSlot(i: int, h: *SlotHeader) {
    if i < 0 || i >= MaxActiveCarriers {
        return
    }
    unsafe "CarrierSlots slot i is written exclusively by carrier i's own OS thread" {
        (*AtomicUintAt(raw.Of(&CarrierSlots.slots[i]))).StoreOrd(raw.Addr(h), 0)
    }
}

/// ActiveCarrierSlot returns the running task's header for the calling OS
/// thread via its bound carrier, or null when the thread is not a carrier
/// running a task. Bounded by active carriers; allocates nothing.
export ActiveCarrierSlot(): *SlotHeader {
    // Edge: relaxed bound read; calling thread's own carrier was bound before running tasks.
    var n := int(CarrierSlots.max.LoadOrd(0))
    if n <= 0 {
        return raw.Null[SlotHeader]()
    }
    if n > MaxActiveCarriers {
        n = MaxActiveCarriers
    }
    me := sys.ThreadId() +% 1
    for i in 0..n {
        unsafe "CarrierSlots arrays are fixed static storage read via relaxed atomics" {
            if (*AtomicU64At(raw.Of(&CarrierSlots.tids[i]))).LoadOrd(0) == me {
                s := (*AtomicUintAt(raw.Of(&CarrierSlots.slots[i]))).LoadOrd(0)
                if s == 0 {
                    return raw.Null[SlotHeader]()
                }
                return raw.FromAddr[SlotHeader](s)
            }
        }
    }
    return raw.Null[SlotHeader]()
}

ExtHash(addr: uint): int {
    return Trunc[int](((addr >> 16) ^ (addr >> 7)) & Trunc[uint](ExtTableMask))
}

ExtLookup(addr: uint): (active: bool, lo: uint, hi: uint) {
    // Edge: relaxed fast-path count; zero unless a task registered an external stack.
    if ExtTable.count.LoadOrd(0) == 0 {
        return (active: false, lo: 0, hi: 0)
    }
    start := ExtHash(addr)
    for k in 0..ExtTableCap {
        idx := (start + k) & ExtTableMask
        unsafe "ExtTable entries are read lock-free with acquire ordering on slots[idx]" {
            // Edge: acquire load pairs with PushExternalStack's release store of slots[idx].
            s := (*AtomicUintAt(raw.Of(&ExtTable.slots[idx]))).LoadOrd(1)
            if s == 0 {
                return (active: false, lo: 0, hi: 0)
            }
            if s == addr {
                return (
                    active: true,
                    lo: (*AtomicUintAt(raw.Of(&ExtTable.lo[idx]))).LoadOrd(0),
                    hi: (*AtomicUintAt(raw.Of(&ExtTable.hi[idx]))).LoadOrd(0),
                )
            }
        }
    }
    return (active: false, lo: 0, hi: 0)
}

/// HasExternalStacks reports whether any task currently holds an active
/// external stack registration. O(1); allocates nothing.
export HasExternalStacks(): bool {
    // Edge: relaxed hint; non-zero while any task holds an external stack registration.
    return ExtTable.count.LoadOrd(0) != 0
}

/// PushExternalStack registers [lo, hi) for task header h, returning the
/// previous registration so nested entries restore LIFO.
/// O(1) expected under ExtTable.lock; allocates nothing.
export PushExternalStack(h: *SlotHeader, lo: uint, hi: uint): (lo: uint, hi: uint, active: bool) {
    if raw.IsNull(h) {
        return (lo: 0, hi: 0, active: false)
    }
    addr := raw.Addr(h)
    Lock(&ExtTable.lock)
    start := ExtHash(addr)
    var first_free: int = -1
    unsafe "ExtTable.lock serializes writers of ExtTable entries" {
        for k in 0..ExtTableCap {
            idx := (start + k) & ExtTableMask
            s := (*AtomicUintAt(raw.Of(&ExtTable.slots[idx]))).LoadOrd(0)
            if s <= 1 && first_free < 0 {
                first_free = idx
            }
            if s == addr {
                prev_lo := (*AtomicUintAt(raw.Of(&ExtTable.lo[idx]))).LoadOrd(0)
                prev_hi := (*AtomicUintAt(raw.Of(&ExtTable.hi[idx]))).LoadOrd(0)
                (*AtomicUintAt(raw.Of(&ExtTable.lo[idx]))).StoreOrd(lo, 0)
                (*AtomicUintAt(raw.Of(&ExtTable.hi[idx]))).StoreOrd(hi, 0)
                dp := raw.PtrCast[u32, u32](raw.Of(&ExtTable.depth[idx]))
                *dp = *dp + 1
                Unlock(&ExtTable.lock)
                return (lo: prev_lo, hi: prev_hi, active: true)
            }
            if s == 0 {
                break
            }
        }
        if first_free < 0 {
            Unlock(&ExtTable.lock)
            Fatal("rt: external stack table full")
        }
        (*AtomicUintAt(raw.Of(&ExtTable.lo[first_free]))).StoreOrd(lo, 0)
        (*AtomicUintAt(raw.Of(&ExtTable.hi[first_free]))).StoreOrd(hi, 0)
        *raw.PtrCast[u32, u32](raw.Of(&ExtTable.depth[first_free])) = 1
        // Edge: count increments before slots[first_free] release-publishes the entry.
        _ = ExtTable.count.Add(1)
        (*AtomicUintAt(raw.Of(&ExtTable.slots[first_free]))).StoreOrd(addr, 2)
    }
    Unlock(&ExtTable.lock)
    return (lo: 0, hi: 0, active: false)
}

/// PopExternalStack restores a task's prior external stack registration on
/// exit, or removes the entry when the outermost registration leaves.
/// O(1) expected; allocates nothing.
export PopExternalStack(slot_addr: uint, prev_lo: uint, prev_hi: uint, prev_active: bool) {
    if slot_addr == 0 {
        return
    }
    Lock(&ExtTable.lock)
    start := ExtHash(slot_addr)
    unsafe "ExtTable.lock serializes writers of ExtTable entries" {
        for k in 0..ExtTableCap {
            idx := (start + k) & ExtTableMask
            s := (*AtomicUintAt(raw.Of(&ExtTable.slots[idx]))).LoadOrd(0)
            if s == 0 {
                break
            }
            if s == slot_addr {
                dp := raw.PtrCast[u32, u32](raw.Of(&ExtTable.depth[idx]))
                if prev_active && *dp > 1 {
                    (*AtomicUintAt(raw.Of(&ExtTable.lo[idx]))).StoreOrd(prev_lo, 0)
                    (*AtomicUintAt(raw.Of(&ExtTable.hi[idx]))).StoreOrd(prev_hi, 0)
                    *dp = *dp - 1
                } else {
                    *dp = 0
                    (*AtomicUintAt(raw.Of(&ExtTable.lo[idx]))).StoreOrd(0, 0)
                    (*AtomicUintAt(raw.Of(&ExtTable.hi[idx]))).StoreOrd(0, 0)
                    // Edge: release tombstone before decrementing count so readers stop seeing addr first.
                    (*AtomicUintAt(raw.Of(&ExtTable.slots[idx]))).StoreOrd(1, 2)
                    if ExtTable.count.Add(-1) == 1 {
                        for i in 0..ExtTableCap {
                            sp_atom := AtomicUintAt(raw.Of(&ExtTable.slots[i]))
                            if (*sp_atom).LoadOrd(0) == 1 {
                                (*sp_atom).StoreOrd(0, 2)
                            }
                        }
                    }
                }
                break
            }
        }
    }
    Unlock(&ExtTable.lock)
}

/// ClearExternalStack removes any stale external stack registration for
/// a dead slot header address before returning it to the region free list.
/// O(1) expected; allocates nothing.
export ClearExternalStack(slot_addr: uint) {
    PopExternalStack(slot_addr, 0, 0, false)
}

/// ExternalStackAt reports the active external stack registration [lo, hi)
/// for h when sp lies off h's task slot. O(1) expected; allocates nothing.
export ExternalStackAt(h: *SlotHeader, sp: uint): (active: bool, lo: uint, hi: uint) {
    if raw.IsNull(h) || SlotTop(sp) != 0 {
        return (active: false, lo: 0, hi: 0)
    }
    return ExtLookup(raw.Addr(h))
}

/// IsExternalStackAddr reports whether sp lies inside the calling thread's
/// active registered external stack [lo, hi). Lock-free; allocates nothing.
export IsExternalStackAddr(sp: uint): bool {
    // Edge: relaxed fast-path count; calling thread already owns any active external stack entry.
    if ExtTable.count.LoadOrd(0) == 0 {
        return false
    }
    h := ActiveCarrierSlot()
    if raw.IsNull(h) {
        return false
    }
    ext := ExtLookup(raw.Addr(h))
    return ext.active && ext.lo != 0 && sp >= ext.lo && sp < ext.hi
}

/// SlotBase is the lowest address of the slot whose top is top.
/// O(1); allocates nothing.
export SlotBase(top: uint): uint {
    for i in 0..2 {
        // Edge: as SlotTop's loads.
        base := Trunc[uint](Regions.r[i].base.Load())
        size := Trunc[uint](Regions.r[i].size.Load())
        if base != 0 && top -% base <= size && top > base {
            return top - (Trunc[uint](1) << Trunc[uint](Regions.r[i].shift.Load()))
        }
    }
    // Edge: as SlotTop's word.
    var w := Regions.base_fn.Load()
    if w != 0 {
        unsafe "the word holds SlotBaseLazy's fn value (EnsureRegion)" {
            f := raw.Read(raw.PtrCast[u64, fn(uint): uint](raw.OfMut(mut w)))
            return f(top)
        }
    }
    return 0
}

// SlotBaseLazy is SlotBase over StackSize.Bytes's classes, by their list.
SlotBaseLazy(top: uint): uint {
    // Edge: as SlotTopLazy's.
    var i := Trunc[int](Regions.lazy.Load())
    for i != 0 {
        base := Trunc[uint](Regions.r[i].base.Load())
        size := Trunc[uint](Regions.r[i].size.Load())
        if top -% base <= size && top > base {
            return top - (Trunc[uint](1) << Trunc[uint](Regions.r[i].shift.Load()))
        }
        i = Trunc[int](Regions.r[i].next.Load())
    }
    return 0
}

/// LazyLookups stores SlotTopLazy's and SlotBaseLazy's fn values in the
/// words SlotTop and SlotBase call them through; EnsureRegion calls it,
/// under its lock, after the first Bytes region is on the list.
/// O(1); allocates nothing.
export LazyLookups() {
    var t: fn(uint): uint = SlotTopLazy
    var b: fn(uint): uint = SlotBaseLazy
    unsafe "t and b are fn values; the words hold their bytes" {
        // Edge: after the list's head (EnsureRegion), so a call through a
        // word walks a list whose words are stored.
        Regions.base_fn.Store(raw.Read(raw.PtrCast[fn(uint): uint, u64](raw.Of(&b))))
        Regions.top_fn.Store(raw.Read(raw.PtrCast[fn(uint): uint, u64](raw.Of(&t))))
    }
}
