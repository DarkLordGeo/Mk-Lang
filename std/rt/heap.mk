// Why: Mk has no C runtime, so the process needs its own general-purpose
// allocator, fast for the small blocks most programs churn through and
// safe to call from any thread.
//
// What: the process heap behind ProcessHeap: HeapAlloc, HeapResize,
// HeapUsable and HeapFree over segments, pages and size classes (Classes),
// the per-carrier magazines (Mag, MagInit), and TrimHeap, which releases
// the empty segments beyond the ones it keeps.
//
// How: it follows mimalloc: 4 MiB segments of 64 KiB pages, 32 size classes
// carved lazily from pages, large spans of whole pages, huge blocks in their
// own reservation. Each segment sits on the span queue of its longest run of
// free pages, so a page or a span is found in O(1) queue steps, never by
// walking the segments. Each carrier has a per-carrier magazine (`Mag`), while every
// page tracks an owning carrier hint (`PageMeta.owner`) and a lock-free
// `xthread_free` CAS freelist (scheduled once per cycle onto `HeapState.delayed`
// via a 2-bit delay state machine). Remote/cross-carrier frees and magazine
// spills push onto `xthread_free` via atomic CAS without ever acquiring
// `HeapState.lock`, and cache refills/sweeps drain `xthread_free` and reclaim
// empty pages back to the segment. The heap never panics: out of memory is
// null.

import std.raw
import std.sys

const SegBytes: int = 4 << 20
const PageBytes: int = 65536
const SmallMax: int = 8192
const LargeMax: int = 1 << 20
const SegMagic: u64 = 0x314B_4D47_4553_4B4D
const KindSmall: u32 = 1
const KindHuge: u32 = 2
const SpanHead: u16 = 0xFFFF
const SpanTail: u16 = 0xFFFE
// HeaderCommit is the committed part of a segment's header page.
const HeaderCommit: int = 8192
// MaxAlign is the largest alignment HeapAlloc serves (1 GiB, std.mem's
// largest too); a larger one, and one that is not a power of two, is a null
// block.
const MaxAlign: int = 1 << 30
// The span queues: queue b in 1 to SpanMaxRun holds the small segments
// whose longest run of free pages is b (SpanMaxRun and over: SpanMaxRun, the
// pages of the largest span), 0 the full ones, and SpanAllFree the ones with
// every page free, searched last so they can go idle and be trimmed.
const SpanMaxRun: int = 16
const SpanAllFree: int = 17
const SpanQueues: int = 18

// 2-bit delayed-free state stored in the low bits of PageMeta.xthread_free.
const DelayUse: uint = 0
const DelayFreeing: uint = 1
const DelayNone: uint = 2
const DelayNever: uint = 3
const DelayMask: uint = 3

/// The 32 small size classes: 16 to 128 by 16,
/// then four per doubling.
export const Classes: [32]int = [16, 32, 48, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 448, 512, 640,
    768, 896, 1024, 1280, 1536, 1792, 2048, 2560, 3072, 3584, 4096, 5120, 6144, 7168, 8192]

// One 64 KiB page's metadata. class is 1 + the class index, SpanHead or
// SpanTail for a large span, 0 free. Exactly 64 bytes so NewSegment and
// segment indexing stay compact.
struct PageMeta {
    class: u16
    span: u16
    block: u16
    capacity: u16
    used: u16
    bump: u16
    committed: u8
    in_list: u8
    index: u16
    free: *u8
    next: *PageMeta
    prev: *PageMeta
    owner: raw.Atomic[u32]
    pad: u32
    xthread_free: raw.Atomic[uint]
    xnext: *PageMeta
}

// At the base of every segment (small and large pages), and of every huge
// reservation, whose block starts at base + max(64 KiB, align).
struct SegHeader {
    magic: u64
    base: uint
    kind: u32
    // idle is 1 while the segment is counted in HeapState.empty: every
    // page free and some page committed (TrimHeap's candidates).
    idle: u32
    // A small segment's free pages; for a huge reservation, the bytes it
    // reserves past its first commit (HeapState.spare's share).
    free_pages: u64
    bytes: int
    cap: int
    // The segment list (HeapState.segs), the heap's first segment at its
    // head for good: prev makes TrimHeap's unlink of a released segment
    // O(1).
    next: *SegHeader
    prev: *SegHeader
    // The list of idle segments (HeapState.idle_head), while idle == 1:
    // O(1) to add, remove and trim.
    idle_prev: *SegHeader
    idle_next: *SegHeader
    // The span queue this segment is on (SpanQueueOf its free_pages) and
    // its links there.
    queue: u32
    queue_prev: *SegHeader
    queue_next: *SegHeader
    // Used in the heap's first segment only: the heads of the span queues,
    // and bit b of queue_mask set while queue b is not empty.
    queue_mask: u64
    queues: [18]*SegHeader
    pages: [64]PageMeta
}

/// The heap's shared cache, in the RtState page; mags is the per-carrier
/// magazine array (MagInit), null until then.
export struct HeapState {
    lock: raw.Atomic[u32]
    segs: *SegHeader
    lists: [32]*PageMeta
    mags: *Mag
    delayed: raw.Atomic[uint]
    // empty counts the small segments with every page free and some page
    // still committed (idle == 1); over mirrors empty > TrimKeepSegs for
    // TrimHeap's test without the lock, written under it on each crossing.
    empty: int
    over: raw.Atomic[u32]
    // The idle segments, newest at the head; TrimHeap trims from the tail,
    // the one empty longest. Under lock.
    idle_head: *SegHeader
    idle_tail: *SegHeader
    // spare is the address space huge blocks may still reserve past what
    // they commit (HugeAlloc takes, HeapFree gives back): HugeSpareBudget
    // from HeapInit, or 0 when the address space is limited
    // (sys.AddressLimited) and before HeapInit.
    spare: raw.Atomic[int]
}

// A carrier's magazine of one small class: a stack of free blocks that only
// code running on that carrier touches, so most small allocations and frees
// take no lock (magazines, Bonwick and Adams, USENIX 2001; the per-CPU
// caches of tcmalloc). A task cannot change carrier inside HeapAlloc or
// HeapFree (neither suspends), and the carrier index comes from the running
// task's slot header, which the scheduler sets before the switch in and
// clears after the switch out; scheduler code and foreign threads have no
// slot and use the shared cache / lock-free remote frees.
struct Mag {
    n: u32
    cap: u32
    items: [64]*u8
}

const MagCarriers: int = 256
const MagClasses: int = 32

const MagCaps: [32]u8 = [64, 64, 64, 64, 64, 64, 64, 64, 48, 48, 48, 48, 32, 32, 32, 32, 24, 24, 24, 24, 16, 14, 12, 10,
    8, 6, 4, 4, 3, 2, 2, 2]

/// MagInit maps the per-carrier magazines of every possible carrier (256
/// entries by 32 classes, committed zero; pages are touched only by the
/// carriers that run). False when the OS refuses: the heap then uses
/// the shared cache and lock-free remote frees alone.
/// O(1): one reservation; allocates nothing from the Heap.
export MagInit(): bool {
    bytes := MagCarriers * MagClasses * SizeOf[Mag]()
    p := sys.Reserve(bytes, 65536)
    if raw.IsNull(p) {
        return false
    }
    if !sys.Commit(p, bytes) {
        sys.Release(p, bytes)
        return false
    }
    unsafe "the RtState page, before any task exists" {
        (*HS()).mags = raw.PtrCast[u8, Mag](p)
    }
    return true
}

// CurrentCarrierOn returns the calling thread's carrier index in 0..255, or -1
// for a foreign thread, scheduler code, or before MagInit, reusing st.
CurrentCarrierOn(st: *RtState, hs: *HeapState): int {
    unsafe "the RtState page and the running task's slot header" {
        if raw.IsNull((*hs).mags) {
            return -1
        }
        if UsesTasks() {
            h := CurrentSlot()
            if raw.IsNull(h) || (*h).carrier == NoCarrier {
                return -1
            }
            return int((*h).carrier)
        }
        sp := StackPointer()
        // Edge: StartOn's SetSysStack stored carrier 0's entry on Main's
        // thread, in program order, before Main ran on that stack, so
        // Main reads it; any other thread's stack pointer lies outside
        // it whether it reads the entry, 0 or half of it (hi is stored
        // first, and a hi of 0 matches no stack pointer).
        lo := Trunc[uint]((*st).sys_lo[0].LoadOrd(0))
        if lo == 0 || sp < lo || sp >= Trunc[uint]((*st).sys_hi[0].LoadOrd(0)) {
            return -1
        }
        return 0
    }
}

// CurrentCarrier returns the calling thread's carrier index in 0..255, or -1
// for a foreign thread, scheduler code, or before MagInit.
CurrentCarrier(hs: *HeapState): int {
    return CurrentCarrierOn(R(), hs)
}

// SegOf returns the 4 MiB-aligned SegHeader containing page metadata m.
SegOf(m: *PageMeta): *SegHeader {
    unsafe "m lies in the SegHeader pages array at the 4 MiB-aligned base" {
        return raw.FromAddr[SegHeader](raw.Addr(m) & ~(Trunc[uint](SegBytes) - 1))
    }
}

// WaitNotFreeing spins briefly while a remote thread holds DelayFreeing to
// finish linking a page onto a delayed-free stack.
WaitNotFreeing(m: *PageMeta) {
    var spins := 0
    unsafe "m is a live segment PageMeta" {
        // Edge: acquire Load synchronizes with FreeRemote's release clear of DelayFreeing
        // after PushDelayedHead wrote m.xnext.
        for ((*m).xthread_free.LoadOrd(1) & DelayMask) == DelayFreeing {
            spins += 1
            if spins >= 64 {
                sys.ThreadYield()
            }
        }
    }
}

// PushDelayedHead prepends m onto the lock-free delayed page stack at head.
PushDelayedHead(head: *raw.Atomic[uint], m: *PageMeta) {
    unsafe "head is a live HeapState or CarrierHeap delayed stack and m holds DelayFreeing" {
        // Edge: relaxed Load feeds CAS; success guarantees exact head before m.xnext publish.
        var cur := (*head).LoadOrd(0)
        for {
            (*m).xnext = raw.FromAddr[PageMeta](cur)
            // Edge: release CAS publishes m.xnext before any Swap/Load sees m on head.
            (ok, value: seen) := (*head).CasOrd(cur, raw.Addr(m), 2, 0, true)
            if ok {
                return
            }
            cur = seen
        }
    }
}

// FreeRemoteChain pushes a pre-linked LIFO chain (head -> ... -> tail) of
// small blocks belonging to page m onto m.xthread_free with one CAS, and
// schedules the page once per drain cycle onto hs.delayed.
FreeRemoteChain(hs: *HeapState, m: *PageMeta, head: *u8, tail: *u8) {
    unsafe "head..tail is a non-empty chain of live small blocks of page m" {
        // Edge: relaxed Load reads head+tag for CAS; retry observes returned value.
        var old := (*m).xthread_free.LoadOrd(0)
        for {
            tag := old & DelayMask
            raw.Write(raw.PtrCast[u8, *u8](tail), raw.FromAddr[u8](old & ~DelayMask))
            new_tag := if tag == DelayUse { DelayFreeing } else { tag }
            // Edge: acq_rel CAS publishes all chain links written above to the drainer.
            (ok, value: seen) := (*m).xthread_free.CasOrd(old, raw.Addr(head) | new_tag, 3, 0, true)
            if ok {
                if tag == DelayUse {
                    PushDelayedHead(raw.Of(&(*hs).delayed), m)
                    // Edge: initial relaxed Load before CAS loop ending DelayFreeing.
                    var cur := (*m).xthread_free.LoadOrd(0)
                    for {
                        // Edge: release CAS orders PushDelayedHead before WaitNotFreeing exits.
                        (ok: ok2, value: seen2) := (*m).xthread_free.CasOrd(cur, (cur & ~DelayMask) | DelayNone, 2, 0, true)
                        if ok2 {
                            break
                        }
                        cur = seen2
                    }
                }
                return
            }
            old = seen
        }
    }
}

// FreeRemote pushes a small block p onto its page's lock-free xthread_free
// CAS freelist without acquiring HeapState.lock, and schedules the page once
// per drain cycle onto hs.delayed.
FreeRemote(hs: *HeapState, m: *PageMeta, p: *u8) {
    FreeRemoteChain(hs, m, p, p)
}

// DrainPageXThread atomically steals all blocks on m.xthread_free into m.free.
// Caller must own m or hold hs.lock. reset_tag resets DelayNone to DelayUse
// when m was popped from a delayed list.
DrainPageXThread(m: *PageMeta, reset_tag: bool) {
    if reset_tag {
        WaitNotFreeing(m)
    }
    unsafe "caller owns m or holds hs.lock; reset_tag implies tag cannot re-enter DelayFreeing" {
        // Edge: relaxed Load reads xthread_free head+tag before CAS steal.
        var old := (*m).xthread_free.LoadOrd(0)
        var head := raw.Null[u8]()
        for {
            tag := old & DelayMask
            ptr := old & ~DelayMask
            new_tag := if reset_tag { DelayUse } else { tag }
            if ptr == 0 && (!reset_tag || tag == DelayUse) {
                return
            }
            // Edge: acq_rel CAS acquires all *p links written by FreeRemote threads.
            (ok, value: seen) := (*m).xthread_free.CasOrd(old, new_tag, 3, 0, true)
            if ok {
                head = raw.FromAddr[u8](ptr)
                break
            }
            old = seen
        }
        if raw.IsNull(head) {
            return
        }
        var tail := head
        var k: u16 = 1
        var next := raw.Read(raw.PtrCast[u8, *u8](tail))
        for !raw.IsNull(next) {
            tail = next
            k += 1
            next = raw.Read(raw.PtrCast[u8, *u8](tail))
        }
        raw.Write(raw.PtrCast[u8, *u8](tail), (*m).free)
        (*m).free = head
        (*m).used -= k
    }
}

// PageCanFree reports whether page m has zero live blocks and is not queued
// on any delayed list.
PageCanFree(m: *PageMeta): bool {
    unsafe "m is a live segment PageMeta" {
        // Edge: acquire Load ensures DelayUse is observed after delayed pop/drain.
        return (*m).used == 0 && ((*m).xthread_free.LoadOrd(1) & DelayMask) == DelayUse
    }
}

// PageHasFree reports whether page m has a local free block or unbumped capacity.
PageHasFree(m: *PageMeta): bool {
    unsafe "caller owns m or holds hs.lock" {
        return !raw.IsNull((*m).free) || (*m).bump < (*m).capacity
    }
}

// PagePop pops one block from m, draining xthread_free first when queued so
// LIFO free order and remotely freed blocks become immediately available.
PagePop(m: *PageMeta): *u8 {
    unsafe "hs.lock is held" {
        // Edge: relaxed load skips CAS drain when no remote blocks are pending.
        if ((*m).xthread_free.LoadOrd(0) & ~DelayMask) != 0 {
            DrainPageXThread(m, false)
        }
        if !raw.IsNull((*m).free) {
            p := (*m).free
            (*m).free = raw.Read(raw.PtrCast[u8, *u8](p))
            (*m).used += 1
            return p
        }
        if (*m).bump < (*m).capacity {
            p := raw.Offset(PageAddr(SegOf(m), int((*m).index)), int((*m).bump) * int((*m).block))
            (*m).bump += 1
            (*m).used += 1
            return p
        }
        return raw.Null[u8]()
    }
}

// PagePopMany pops up to max_n blocks from m into dst[0..got-1] in allocation
// order, draining xthread_free once up front. Caller holds hs.lock.
PagePopMany(m: *PageMeta, dst: **u8, max_n: int): int {
    unsafe "hs.lock is held; dst has room for max_n pointers" {
        // Edge: relaxed load skips CAS drain when no remote blocks are pending.
        if ((*m).xthread_free.LoadOrd(0) & ~DelayMask) != 0 {
            DrainPageXThread(m, false)
        }
        var got := 0
        var fl := (*m).free
        for got < max_n && !raw.IsNull(fl) {
            raw.Write(raw.Offset(dst, got), fl)
            fl = raw.Read(raw.PtrCast[u8, *u8](fl))
            got = got +% 1
        }
        (*m).free = fl
        avail := int((*m).capacity) -% int((*m).bump)
        if got < max_n && avail > 0 {
            need := max_n -% got
            take := if need < avail { need } else { avail }
            blk := int((*m).block)
            var ptr := raw.Offset(PageAddr(SegOf(m), int((*m).index)), int((*m).bump) *% blk)
            for _ in 0..take {
                raw.Write(raw.Offset(dst, got), ptr)
                ptr = raw.Offset(ptr, blk)
                got = got +% 1
            }
            (*m).bump = (*m).bump +% Trunc[u16](take)
        }
        if got > 0 {
            (*m).used = (*m).used +% Trunc[u16](got)
        }
        return got
    }
}

// PageListPush and PageListRemove link/unlink m in a doubly-linked page list.
PageListPush(head: **PageMeta, m: *PageMeta) {
    unsafe "caller owns the list" {
        h := *head
        (*m).prev = raw.Null[PageMeta]()
        (*m).next = h
        if !raw.IsNull(h) {
            (*h).prev = m
        }
        *head = m
        (*m).in_list = 1
    }
}

PageListRemove(head: **PageMeta, m: *PageMeta) {
    unsafe "caller owns the list" {
        if raw.IsNull((*m).prev) {
            *head = (*m).next
        } else {
            (*(*m).prev).next = (*m).next
        }
        if !raw.IsNull((*m).next) {
            (*(*m).next).prev = (*m).prev
        }
        (*m).next = raw.Null[PageMeta]()
        (*m).prev = raw.Null[PageMeta]()
        (*m).in_list = 0
    }
}

// DrainGlobalDelayed pops hs.delayed under hs.lock, drains xthread_free on
// each page, relinks partial pages, and reclaims empty pages.
DrainGlobalDelayed(hs: *HeapState) {
    unsafe "hs.lock is held" {
        for {
            // Edge: relaxed quick check avoids Swap when empty under lock.
            if (*hs).delayed.LoadOrd(0) == 0 {
                return
            }
            // Edge: acq_rel Swap takes all pages pushed to hs.delayed.
            var m := raw.FromAddr[PageMeta]((*hs).delayed.SwapOrd(0, 3))
            for !raw.IsNull(m) {
                nxt := (*m).xnext
                (*m).xnext = raw.Null[PageMeta]()
                DrainPageXThread(m, true)
                ci := int((*m).class) - 1
                if (*m).in_list == 0 && PageHasFree(m) {
                    PageListPush(raw.Of(&(*hs).lists[ci]), m)
                }
                if PageCanFree(m) && !(raw.Same((*hs).lists[ci], m) && raw.IsNull((*m).next)) {
                    if (*m).in_list != 0 {
                        PageListRemove(raw.Of(&(*hs).lists[ci]), m)
                    }
                    FreePages(hs, SegOf(m), int((*m).index), 1)
                }
                m = nxt
            }
        }
    }
}

/// FlushCarrier flushes carrier cid's magazines and drains delayed frees so
/// idle trims can reclaim empty segments. Called by std.task Idle.
export FlushCarrier(cid: int) {
    if raw.IsNull(R()) {
        return
    }
    AbandonCarrier(cid)
    hs := HS()
    unsafe "the shared cache, under its lock" {
        // Edge: quick check sweeps remotely freed pages before TrimHeap.
        if (*hs).delayed.LoadOrd(0) != 0 {
            Lock(&(*hs).lock)
            DrainGlobalDelayed(hs)
            Unlock(&(*hs).lock)
        }
    }
}

/// AbandonCarrier flushes carrier cid's magazine blocks back to their pages
/// via lock-free xthread_free on carrier exit. Allocates nothing.
export AbandonCarrier(cid: int) {
    if raw.IsNull(R()) || cid < 0 || cid >= MagCarriers {
        return
    }
    hs := HS()
    unsafe "hs.mags has 256 * 32 entries and caller owns carrier cid's exit" {
        if raw.IsNull((*hs).mags) {
            return
        }
        base := cid * MagClasses
        for ci in 0..MagClasses {
            mg := raw.Offset((*hs).mags, base + ci)
            n := int((*mg).n)
            (*mg).n = 0
            if n == 0 {
                continue
            }
            items := raw.Of(&(*mg).items[0])
            var cur_m := raw.Null[PageMeta]()
            var run_head := raw.Null[u8]()
            var run_tail := raw.Null[u8]()
            for j in 0..n {
                q := raw.Read(raw.Offset(items, j))
                qh := HeaderOf(q, 16)
                qm := raw.Of(&(*qh).pages[Trunc[int]((raw.Addr(q) & Trunc[uint](SegBytes - 1)) >> 16)])
                if raw.Same(qm, cur_m) {
                    raw.Write(raw.PtrCast[u8, *u8](q), run_head)
                    run_head = q
                } else {
                    if !raw.IsNull(cur_m) {
                        FreeRemoteChain(hs, cur_m, run_head, run_tail)
                    }
                    cur_m = qm
                    run_head = q
                    run_tail = q
                }
            }
            if !raw.IsNull(cur_m) {
                FreeRemoteChain(hs, cur_m, run_head, run_tail)
            }
        }
    }
}

// MagAlloc pops m, or refills it with up to cap / 2 blocks from the shared
// cache under one lock. Keeps SmallAlloc's address order on fresh pages.
MagAlloc(hs: *HeapState, m: *Mag, ci: int): *u8 {
    unsafe "m is this carrier's magazine" {
        if (*m).cap == 0 {
            caps := &MagCaps
            (*m).cap = u32(caps[ci])
        }
        n0 := (*m).n
        if n0 > 0 {
            n1 := n0 -% 1
            (*m).n = n1
            return raw.Read(raw.Offset(raw.Of(&(*m).items[0]), int(n1)))
        }
        cid := CurrentCarrier(hs)
        claim := if cid >= 0 { Trunc[u32](cid +% 1) } else { 0 }
        half := int((*m).cap / 2)
        dst := raw.Of(&(*m).items[0])
        classes := &Classes
        cls := classes[ci]
        var p := raw.Null[u8]()
        var filled := 0
        Lock(&(*hs).lock)
        // Edge: quick relaxed check sweeps remotely freed pages before scanning hs.lists.
        if (*hs).delayed.LoadOrd(0) != 0 {
            DrainGlobalDelayed(hs)
        }
        var pg := (*hs).lists[ci]
        for !raw.IsNull(pg) {
            if raw.IsNull(p) {
                p = PagePop(pg)
                if raw.IsNull(p) {
                    nxt := (*pg).next
                    ListRemove(hs, ci, pg)
                    pg = nxt
                    continue
                }
                // Edge: relaxed Load assigns owner hint on first carrier claim.
                if claim != 0 && (*pg).owner.LoadOrd(0) == 0 {
                    // Edge: release Store publishes carrier owner hint for future HeapFree.
                    (*pg).owner.StoreOrd(claim, 2)
                }
            }
            if filled < half {
                got := PagePopMany(pg, raw.Offset(dst, filled), half -% filled)
                if got > 0 {
                    if claim != 0 && (*pg).owner.LoadOrd(0) == 0 {
                        (*pg).owner.StoreOrd(claim, 2)
                    }
                    filled = filled +% got
                }
            }
            if filled >= half {
                break
            }
            nxt := (*pg).next
            ListRemove(hs, ci, pg)
            pg = nxt
        }
        for raw.IsNull(p) || filled < half {
            (s, i: idx) := FindRun(hs, 1)
            if raw.IsNull(s) || !TakePages(hs, s, idx, 1) {
                break
            }
            npg := raw.Of(&(*s).pages[idx])
            (*npg).class = Trunc[u16](ci +% 1)
            (*npg).block = Trunc[u16](cls)
            (*npg).capacity = Trunc[u16](PageBytes / cls)
            (*npg).bump = 0
            (*npg).used = 0
            (*npg).free = raw.Null[u8]()
            (*npg).xnext = raw.Null[PageMeta]()
            // Edge: initializes owner hint and DelayUse before first block escapes.
            (*npg).owner.StoreOrd(claim, 2)
            (*npg).xthread_free.StoreOrd(DelayUse, 2)
            ListPush(hs, ci, npg)
            if raw.IsNull(p) {
                p = PagePop(npg)
            }
            if filled < half {
                filled = filled +% PagePopMany(npg, raw.Offset(dst, filled), half -% filled)
            }
        }
        Unlock(&(*hs).lock)
        (*m).n = Trunc[u32](filled)
        var i := 0
        var j := filled -% 1
        for i < j {
            t := raw.Read(raw.Offset(dst, i))
            raw.Write(raw.Offset(dst, i), raw.Read(raw.Offset(dst, j)))
            raw.Write(raw.Offset(dst, j), t)
            i = i +% 1
            j = j -% 1
        }
        return p
    }
}

// MagFree pushes p on m, or spills the newer half of a full m plus p onto each
// page's lock-free xthread_free CAS freelist without acquiring HeapState.lock,
// coalescing consecutive same-page blocks into one CAS chain.
MagFree(hs: *HeapState, m: *Mag, p: *u8) {
    unsafe "m is this carrier's magazine; p is a small block" {
        if (*m).cap == 0 {
            ph := HeaderOf(p, 16)
            pm := raw.Of(&(*ph).pages[Trunc[int]((raw.Addr(p) & Trunc[uint](SegBytes - 1)) >> 16)])
            caps := &MagCaps
            (*m).cap = u32(caps[int((*pm).class) -% 1])
        }
        n0 := (*m).n
        if n0 < (*m).cap {
            raw.Write(raw.Offset(raw.Of(&(*m).items[0]), int(n0)), p)
            (*m).n = n0 +% 1
            return
        }
        h := (*m).cap / 2
        e := n0
        (*m).n = h
        count := int(e) -% int(h) +% 1
        items := raw.Of(&(*m).items[0])
        var cur_m := raw.Null[PageMeta]()
        var run_head := raw.Null[u8]()
        var run_tail := raw.Null[u8]()
        for step in 0..count {
            q := if step == count -% 1 { p } else { raw.Read(raw.Offset(items, int(h) +% step)) }
            qh := HeaderOf(q, 16)
            qm := raw.Of(&(*qh).pages[Trunc[int]((raw.Addr(q) & Trunc[uint](SegBytes - 1)) >> 16)])
            if raw.Same(qm, cur_m) {
                raw.Write(raw.PtrCast[u8, *u8](q), run_head)
                run_head = q
            } else {
                if !raw.IsNull(cur_m) {
                    FreeRemoteChain(hs, cur_m, run_head, run_tail)
                }
                cur_m = qm
                run_head = q
                run_tail = q
            }
        }
        if !raw.IsNull(cur_m) {
            FreeRemoteChain(hs, cur_m, run_head, run_tail)
        }
    }
}

HS(): *HeapState {
    unsafe "Init ran, so R() is the page it mapped, which lives until exit" {
        return raw.Of(&(*R()).hs)
    }
}

// Real reports whether p is a block, not the dangling pointer of a
// zero-size request (below 4 MiB).
Real(p: *u8): bool {
    return raw.Addr(p) >= Trunc[uint](SegBytes)
}

// SmallClassOf is the smallest class holding n (1 <= n <= SmallMax), with
// no loop. O(1): the classes are 16 to 128 by 16, then four per doubling,
// so the index is computed from n's top bits (the bin computation of
// mimalloc's mi_bin, or jemalloc's size-class table, without a table):
// (n + 15) / 16 - 1 up to 128; above, with v = n - 1 and b its top bit (7
// to 12), 8 + 4 (b - 7) + the two bits of v below b. RT-Heap-SmallClassOf
// checks it against ClassIndex and the scan for every n.
SmallClassOf(n: int): int {
    if n <= 128 {
        if n <= 16 {
            return 0
        }
        return (n -% 1) >> 4
    }
    v := Trunc[u64](n -% 1)
    b := 63 -% raw.Clz64(v)
    return 8 +% ((b -% 7) << 2) +% Trunc[int]((v >> Trunc[u64](b -% 2)) & 3)
}

// ClassIndex is the smallest class holding n whose size is a multiple of
// align (1 <= n <= SmallMax, align a power of two <= 4096): SmallClassOf's
// class, kept in 0 to 31 for any n, then a step. Every class is a
// multiple of 16, so align <= 16 needs no step; a larger align steps up to
// the first class that is its multiple (a few steps; n >= align, so the
// step ends by the next power of two). RT-Heap-ClassIndex checks the
// result against the linear scan for every n and align.
ClassIndex(n: int, align: int): int {
    var i := SmallClassOf(n)
    if i < 0 {
        i = 0
    }
    if i > 31 {
        return 31
    }
    // A power of two of 16 or less divides every class, so the step below
    // would not move: skip it, and its division by a value only known at
    // run time. Any other align still takes the step (HeapAlloc passes
    // powers of two only, so never 0, which the division traps on).
    if align >= 1 && align <= 16 && align & (align - 1) == 0 {
        return i
    }
    classes := &Classes
    for i < 31 && classes[i] % align != 0 {
        i += 1
    }
    return i
}

// PageAddr is the first byte of page i of segment s.
PageAddr(s: *SegHeader, i: int): *u8 {
    unsafe "page i lies inside segment s" {
        return raw.FromAddr[u8](raw.Addr(s) + Trunc[uint](i * PageBytes))
    }
}

// NewSegment reserves a segment, commits its header and links it: the
// first one at the head of hs.segs, where it stays and holds the span
// queues, every later one just after it; then on queue SpanAllFree.
NewSegment(hs: *HeapState): *SegHeader {
    p := sys.Reserve(SegBytes, SegBytes)
    if raw.IsNull(p) {
        return raw.Null[SegHeader]()
    }
    if !sys.Commit(p, HeaderCommit) {
        sys.Release(p, SegBytes)
        return raw.Null[SegHeader]()
    }
    unsafe "p is the fresh segment, its header page committed and zero" {
        s := raw.PtrCast[u8, SegHeader](p)
        (*s).magic = SegMagic
        (*s).base = raw.Addr(p)
        (*s).kind = KindSmall
        (*s).free_pages = AllFree
        (*s).bytes = SegBytes
        root := (*hs).segs
        if raw.IsNull(root) {
            (*hs).segs = s
        } else {
            n := (*root).next
            (*s).prev = root
            (*s).next = n
            if !raw.IsNull(n) {
                (*n).prev = s
            }
            (*root).next = s
        }
        QueueLink((*hs).segs, s)
        return s
    }
}

// SpanQueueOf is the span queue of a small segment whose free pages are f:
// SpanAllFree when every page is free, else the length of f's longest run
// of set bits, at most SpanMaxRun. After j steps of run &= run >> 1, bit i
// of run is set exactly when bits i to i + j of f are, so the steps until
// run is 0 are the longest run's length. O(SpanMaxRun).
SpanQueueOf(f: u64): int {
    if f == AllFree {
        return SpanAllFree
    }
    var run := f
    var n := 0
    for run != 0 && n < SpanMaxRun {
        run = run & (run >> 1)
        n += 1
    }
    return n
}

// QueueLink puts s at the head of the span queue of its free pages, among
// the queues of root (the heap's first segment); QueueUnlink takes it off
// its queue. The cache lock is held. O(1) each, besides SpanQueueOf.
QueueLink(root: *SegHeader, s: *SegHeader) {
    unsafe "root and s are segments of one cache, under its lock" {
        q := SpanQueueOf((*s).free_pages)
        h := (*root).queues[q]
        (*s).queue = Trunc[u32](q)
        (*s).queue_prev = raw.Null[SegHeader]()
        (*s).queue_next = h
        if !raw.IsNull(h) {
            (*h).queue_prev = s
        }
        (*root).queues[q] = s
        (*root).queue_mask = (*root).queue_mask | (Trunc[u64](1) << Trunc[u64](q))
    }
}

QueueUnlink(root: *SegHeader, s: *SegHeader) {
    unsafe "root and s are segments of one cache, under its lock" {
        q := int((*s).queue)
        p := (*s).queue_prev
        n := (*s).queue_next
        if raw.IsNull(p) {
            (*root).queues[q] = n
            if raw.IsNull(n) {
                (*root).queue_mask = (*root).queue_mask & ~(Trunc[u64](1) << Trunc[u64](q))
            }
        } else {
            (*p).queue_next = n
        }
        if !raw.IsNull(n) {
            (*n).queue_prev = p
        }
        (*s).queue_prev = raw.Null[SegHeader]()
        (*s).queue_next = raw.Null[SegHeader]()
    }
}

// Requeue moves s to the span queue of its free pages after they changed,
// when that is another queue. The cache lock is held.
Requeue(hs: *HeapState, s: *SegHeader) {
    unsafe "the segments of the cache, under its lock" {
        if SpanQueueOf((*s).free_pages) != int((*s).queue) {
            root := (*hs).segs
            QueueUnlink(root, s)
            QueueLink(root, s)
        }
    }
}

// SpanFind is the segment with the fewest free pages in a row that still
// holds k (1 <= k <= SpanMaxRun), with the lowest index of such a run
// there, or a null segment: the head of the first span queue from k up that
// is not empty (one Ctz64 over the queue mask), and RunIn over its map.
// O(k), whatever the number of segments.
SpanFind(hs: *HeapState, k: int): (s: *SegHeader, i: int) {
    unsafe "the segments of the cache, under its lock" {
        root := (*hs).segs
        if raw.IsNull(root) {
            return (s: root, i: -1)
        }
        m := (*root).queue_mask >> Trunc[u64](k)
        if m == 0 {
            return (s: raw.Null[SegHeader](), i: -1)
        }
        s := (*root).queues[k + raw.Ctz64(m)]
        return (s: s, i: RunIn((*s).free_pages, k))
    }
}

// CommitPages commits pages [i, i+k) of s that are not committed yet.
CommitPages(s: *SegHeader, i: int, k: int): bool {
    unsafe "pages of segment s" {
        for j in i..i + k {
            if (*s).pages[j].committed == 0 {
                if !sys.Commit(PageAddr(s, j), PageBytes) {
                    return false
                }
                (*s).pages[j].committed = 1
                (*s).pages[j].index = Trunc[u16](j)
            }
        }
    }
    return true
}

// FindRun finds k free pages in a row in some segment (a new one if
// needed); it returns the segment and the first index, or a null segment.
// Best fit over the span queues (SpanFind): O(k) for k <= SpanMaxRun,
// whatever the number of segments; the header page (bit 0) is never free.
// The segments with every page free come last, so the others fill first
// and the empty ones can stay empty for TrimHeap.
FindRun(hs: *HeapState, k: int): (s: *SegHeader, i: int) {
    (s, i) := SpanFind(hs, k)
    if !raw.IsNull(s) {
        return (s: s, i: i)
    }
    unsafe "the cache, under its lock" {
        // Edge: quick relaxed check sweeps remotely freed unowned pages before NewSegment.
        if (*hs).delayed.LoadOrd(0) != 0 {
            DrainGlobalDelayed(hs)
            (s: s2, i: i2) := SpanFind(hs, k)
            if !raw.IsNull(s2) {
                return (s: s2, i: i2)
            }
        }
    }
    n := NewSegment(hs)
    return (s: n, i: 1)
}

// RunIn is the lowest i with bits i to i + k - 1 of f all set, or -1:
// f AND-ed with itself shifted right by 1 to k - 1 has bit i set exactly
// then (a shift brings in zeros, so no run passes bit 63), and Ctz64 finds
// the lowest. O(k). RT-Heap-RunIn checks it against the bit-by-bit scan.
RunIn(f: u64, k: int): int {
    var run := f
    for j in 1..k {
        if run == 0 {
            return -1
        }
        run = run & (f >> Trunc[u64](j))
    }
    return if run == 0 { -1 } else { raw.Ctz64(run) }
}

// TakePages marks pages [i, i+k) of s used and commits them, and moves s
// to the span queue of the pages left free.
TakePages(hs: *HeapState, s: *SegHeader, i: int, k: int): bool {
    if !CommitPages(s, i, k) {
        return false
    }
    unsafe "pages of segment s, under the cache lock" {
        for j in i..i + k {
            (*s).free_pages = (*s).free_pages & ~(Trunc[u64](1) << Trunc[u64](j))
        }
        if (*s).idle == 1 {
            IdleUnlink(hs, s)
        }
    }
    Requeue(hs, s)
    return true
}

// IdleLink adds s to the head of hs's idle list and counts it (idle 0 to
// 1); IdleUnlink removes it and uncounts it (1 to 0). The cache lock is
// held. O(1) each.
IdleLink(hs: *HeapState, s: *SegHeader) {
    unsafe "the shared cache and segment s, under its lock" {
        (*s).idle = 1
        (*s).idle_prev = raw.Null[SegHeader]()
        (*s).idle_next = (*hs).idle_head
        if raw.IsNull((*hs).idle_head) {
            (*hs).idle_tail = s
        } else {
            (*(*hs).idle_head).idle_prev = s
        }
        (*hs).idle_head = s
        EmptyAdd(hs, 1)
    }
}

IdleUnlink(hs: *HeapState, s: *SegHeader) {
    unsafe "the shared cache and segment s, under its lock" {
        p := (*s).idle_prev
        n := (*s).idle_next
        if raw.IsNull(p) {
            (*hs).idle_head = n
        } else {
            (*p).idle_next = n
        }
        if raw.IsNull(n) {
            (*hs).idle_tail = p
        } else {
            (*n).idle_prev = p
        }
        (*s).idle_prev = raw.Null[SegHeader]()
        (*s).idle_next = raw.Null[SegHeader]()
        (*s).idle = 0
        EmptyAdd(hs, -1)
    }
}

// AllFree is a small segment's free_pages with every page but the header
// free.
const AllFree: u64 = 0xFFFF_FFFF_FFFF_FFFE

// TrimKeepSegs is how many empty segments keep their pages.
const TrimKeepSegs: int = 8

// EmptyAdd changes hs's count of committed empty segments by d; the cache
// lock is held.
EmptyAdd(hs: *HeapState, d: int) {
    unsafe "the shared cache, under its lock" {
        (*hs).empty += d
        if d > 0 && (*hs).empty == TrimKeepSegs + 1 {
            // Edge: none needed; a hint for TrimHeap, which rechecks under
            // the lock.
            (*hs).over.Store(1)
        } else if d < 0 && (*hs).empty == TrimKeepSegs {
            (*hs).over.Store(0)
        }
    }
}

/// TrimHeap releases up to TrimHeapBatch empty segments beyond the
/// TrimKeepSegs empty ones that keep their pages, the ones empty longest
/// first, and says whether it did any. Called by an idle carrier (std.task
/// Idle), never on an allocation or a free. Each segment costs O(1) list
/// steps and one system call, under the cache lock: an empty segment holds
/// no block and none of its pages is on a list, so nothing reads it once it
/// is off the segment list and its span queue. The heap's first segment,
/// which holds the span queues, stays: its pages above the header are
/// decommitted instead, and a later TakePages commits each again through
/// its committed flag (so the Decommit cannot move outside the lock without
/// a TakePages committing a page it then drops). The lock is let go between
/// segments, so an allocation waits for one system call at most.
export TrimHeap(): bool {
    if raw.IsNull(R()) {
        return false
    }
    return TrimOn(HS())
}

// TrimOn is TrimHeap over the cache hs.
TrimOn(hs: *HeapState): bool {
    var did := false
    unsafe "the shared cache, under its lock" {
        // Edge: quick relaxed check reclaims unowned pages freed remotely before trimming.
        if (*hs).delayed.LoadOrd(0) != 0 {
            Lock(&(*hs).lock)
            DrainGlobalDelayed(hs)
            Unlock(&(*hs).lock)
        }
        for _ in 0..TrimHeapBatch {
            // Edge: none needed; a hint, and a missed trim waits for the
            // next idle pass.
            if (*hs).over.Load() == 0 {
                return did
            }
            Lock(&(*hs).lock)
            s := (*hs).idle_tail
            if (*hs).empty <= TrimKeepSegs || raw.IsNull(s) {
                Unlock(&(*hs).lock)
                return did
            }
            IdleUnlink(hs, s)
            root := (*hs).segs
            if raw.Same(s, root) {
                sys.Decommit(PageAddr(s, 1), SegBytes - PageBytes)
                for j in 1..64 {
                    (*s).pages[j].committed = 0
                }
            } else {
                // Not the first segment, so prev is not null.
                p := (*s).prev
                n := (*s).next
                (*p).next = n
                if !raw.IsNull(n) {
                    (*n).prev = p
                }
                QueueUnlink(root, s)
                sys.Release(raw.PtrCast[SegHeader, u8](s), SegBytes)
            }
            Unlock(&(*hs).lock)
            did = true
        }
    }
    return did
}

// TrimHeapBatch bounds the segments one TrimHeap call trims (16 MiB), so
// an idle carrier returns to its poller soon.
const TrimHeapBatch: int = 4

/// HeapEmptySegments is the count of empty segments that keep committed
/// pages, for the trim tests.
/// O(1): one read of the kept count under the cache lock; allocates nothing.
export HeapEmptySegments(): int {
    if raw.IsNull(R()) {
        return 0
    }
    hs := HS()
    unsafe "the shared cache, under its lock" {
        Lock(&(*hs).lock)
        DrainGlobalDelayed(hs)
        n := (*hs).empty
        Unlock(&(*hs).lock)
        return n
    }
}

// FreePages returns pages [i, i+k) of s to the segment (still committed),
// moves s to the span queue of its free pages, and makes it idle when every
// page is free.
FreePages(hs: *HeapState, s: *SegHeader, i: int, k: int) {
    unsafe "pages of segment s, under the cache lock" {
        for j in i..i + k {
            (*s).pages[j].class = 0
            (*s).pages[j].span = 0
            (*s).pages[j].used = 0
            (*s).pages[j].bump = 0
            (*s).pages[j].free = raw.Null[u8]()
            (*s).pages[j].xnext = raw.Null[PageMeta]()
            // Edge: under hs.lock with zero live blocks; clear page ownership and xthread_free.
            (*s).pages[j].owner.StoreOrd(0, 2)
            (*s).pages[j].xthread_free.StoreOrd(DelayUse, 2)
            (*s).free_pages = (*s).free_pages | (Trunc[u64](1) << Trunc[u64](j))
        }
        if (*s).free_pages == AllFree && (*s).idle == 0 {
            IdleLink(hs, s)
        }
    }
    Requeue(hs, s)
}

// ListPush and ListRemove keep a class's list of pages with free blocks.
ListPush(hs: *HeapState, ci: int, m: *PageMeta) {
    unsafe "a page of the cache, under its lock" {
        PageListPush(raw.Of(&(*hs).lists[ci]), m)
    }
}

ListRemove(hs: *HeapState, ci: int, m: *PageMeta) {
    unsafe "a page of the cache, under its lock" {
        PageListRemove(raw.Of(&(*hs).lists[ci]), m)
    }
}

// SmallAlloc pops a block of class ci from the shared cache under hs.lock.
SmallAlloc(hs: *HeapState, ci: int): *u8 {
    return SmallAllocClaim(hs, ci, 0)
}

// SmallAllocClaim pops a block of class ci under hs.lock, tagging an unowned
// page with claim (cid + 1) when claimed for a carrier magazine refill.
SmallAllocClaim(hs: *HeapState, ci: int, claim: u32): *u8 {
    unsafe "hs.lock is held" {
        // Edge: quick relaxed check sweeps remotely freed pages before scanning hs.lists.
        if (*hs).delayed.LoadOrd(0) != 0 {
            DrainGlobalDelayed(hs)
        }
        var pg := (*hs).lists[ci]
        for !raw.IsNull(pg) {
            p := PagePop(pg)
            if !raw.IsNull(p) {
                // Edge: relaxed Load assigns owner hint on first carrier claim.
                if claim != 0 && (*pg).owner.LoadOrd(0) == 0 {
                    // Edge: release Store publishes carrier owner hint for future HeapFree.
                    (*pg).owner.StoreOrd(claim, 2)
                }
                return p
            }
            nxt := (*pg).next
            ListRemove(hs, ci, pg)
            pg = nxt
        }
        (s, i) := FindRun(hs, 1)
        if raw.IsNull(s) || !TakePages(hs, s, i, 1) {
            return raw.Null[u8]()
        }
        pg = raw.Of(&(*s).pages[i])
        classes := &Classes
        cls := classes[ci]
        (*pg).class = Trunc[u16](ci + 1)
        (*pg).block = Trunc[u16](cls)
        (*pg).capacity = Trunc[u16](PageBytes / cls)
        (*pg).bump = 0
        (*pg).used = 0
        (*pg).free = raw.Null[u8]()
        (*pg).xnext = raw.Null[PageMeta]()
        // Edge: initializes owner hint and DelayUse before first block escapes.
        (*pg).owner.StoreOrd(claim, 2)
        (*pg).xthread_free.StoreOrd(DelayUse, 2)
        ListPush(hs, ci, pg)
        return PagePop(pg)
    }
}

// LargeAlloc takes a span of whole pages for 8 KiB < n <= 1 MiB.
LargeAlloc(hs: *HeapState, n: int): *u8 {
    k := (n + PageBytes - 1) / PageBytes
    (s, i) := FindRun(hs, k)
    if raw.IsNull(s) || !TakePages(hs, s, i, k) {
        return raw.Null[u8]()
    }
    unsafe "the span's pages, under the cache lock" {
        (*s).pages[i].class = SpanHead
        (*s).pages[i].span = Trunc[u16](k)
        for j in i + 1..i + k {
            (*s).pages[j].class = SpanTail
            (*s).pages[j].block = Trunc[u16](i)
        }
    }
    return PageAddr(s, i)
}

// HugeAlloc gives a request over 1 MiB, or aligned beyond 4 KiB, its own
// reservation. The request's pages are committed whole, so the commit
// limit fails here; the reservation spans HugeSpare times them (at most
// HugeSpareMax more, and only while HugeSpareBudget lasts), or just them
// when the address space refuses the larger one, so HeapResize can grow
// the block in place by committing more of it. A growing list then
// neither copies its elements nor touches fresh pages for them at each
// doubling, as it would with a new block.
HugeAlloc(size: int, align: int): *u8 {
    var lead := PageBytes
    if align > lead {
        lead = align
    }
    var res_align := SegBytes
    if align > res_align {
        res_align = align
    }
    if size > (1 << 46) {
        return raw.Null[u8]()
    }
    total := (lead + size + PageBytes - 1) / PageBytes * PageBytes
    // The spare part is total * 15 below HugeSpareMax, which the compare
    // keeps from wrapping, else HugeSpareMax; total is under 2^63 - 2^34
    // (lead is at most MaxAlign, size at most 2^46), so the sum does
    // not wrap either. Wrapping operators keep their checks out of every
    // program's heap.
    var extra := HugeSpareMax
    if total < HugeSpareMax / (HugeSpare - 1) {
        extra = total *% (HugeSpare - 1)
    }
    // Edge: the atomic debit tests the shared spare budget's old balance.
    // An insufficient balance leaves the allocation with no spare and
    // restores the debit.
    hs := HS()
    unsafe "the RtState page" {
        if (*hs).spare.Add(0 -% extra) < extra {
            // Edge: refund the failed debit without losing other updates.
            _ = (*hs).spare.Add(extra)
            extra = 0
        }
    }
    var base := sys.Reserve(total +% extra, res_align)
    if raw.IsNull(base) && extra != 0 {
        unsafe "the RtState page" {
            // Edge: refund the spare debit before retrying without spare.
            _ = (*hs).spare.Add(extra)
        }
        extra = 0
        base = sys.Reserve(total, res_align)
    }
    if raw.IsNull(base) {
        return base
    }
    if !sys.Commit(base, total) {
        sys.Release(base, total +% extra)
        unsafe "the RtState page" {
            // Edge: return the spare charge after releasing the reservation.
            _ = (*hs).spare.Add(extra)
        }
        return raw.Null[u8]()
    }
    unsafe "base is the fresh reservation, its first total bytes committed" {
        p := raw.Offset(base, lead)
        HugeHeader(base, base, total +% extra, total - lead, extra)
        HugeHeader(raw.Offset(p, -PageBytes), base, total +% extra, total - lead, extra)
        return p
    }
}

// HugeSpare is how many times a huge block's first pages its reservation
// spans, HugeSpareMax the most address space one block reserves past them
// (16 GiB), and HugeSpareBudget the most all live huge blocks reserve past
// what they first commit (64 GiB, an eighth of a 39-bit AArch64 address
// space). A list that doubles from a block's first size grows in place four
// times before it needs a new block. Address space is not memory: the part
// not committed costs no commit charge and no page. It is virtual size,
// though: a request aligned over 4 KiB is huge too, so 100 bytes at an
// alignment of 8 KiB reserve 2 MiB. Where the address space is limited
// (Linux RLIMIT_AS, ulimit -v), HeapInit leaves the budget at 0 and a huge
// block reserves only its pages, as other reservations need that space. On
// Linux a growing huge block is two mappings (the committed pages and the
// rest), one more than before against vm.max_map_count.
const HugeSpare: int = 16
const HugeSpareMax: int = 1 << 34
const HugeSpareBudget: int = 1 << 36

// HugeGrow commits the pages of p's reservation that a size of new needs
// past its capacity, and says whether it could: false when new does not
// fit the reservation, or the OS refuses the commit (the commit limit), and
// then nothing changed. Both headers of the reservation (the one at base,
// and the one below p, which HeaderOf reads at an alignment of 4 MiB or
// more) get the new capacity. Only the block's owner resizes or frees it,
// so the headers need no lock.
HugeGrow(h: *SegHeader, p: *u8, new: int): bool {
    unsafe "h is the header of p's huge reservation; p is live" {
        // The offsets lie inside the reservation (bytes, under 2^63):
        // lead < bytes, new <= bytes - lead once past the compare, and the
        // page rounding stays under bytes, so the wrapping operators are
        // exact.
        base := (*h).base
        lead := Trunc[int](raw.Addr(p) -% base)
        if new > (*h).bytes -% lead {
            return false
        }
        have := lead +% (*h).cap
        want := (lead +% new +% (PageBytes - 1)) & -PageBytes
        if !sys.Commit(raw.FromAddr[u8](base +% Trunc[uint](have)), want -% have) {
            return false
        }
        cap := want -% lead
        (*raw.PtrCast[u8, SegHeader](raw.Offset(p, -PageBytes))).cap = cap
        (*raw.FromAddr[SegHeader](base)).cap = cap
        return true
    }
}

// HugeHeader writes a huge reservation's header at at: bytes is the whole
// reservation (what Release takes), cap the committed bytes from the block's
// start.
HugeHeader(at: *u8, base: *u8, total: int, cap: int, extra: int) {
    unsafe "at is committed memory of the reservation" {
        h := raw.PtrCast[u8, SegHeader](at)
        (*h).magic = SegMagic
        (*h).base = raw.Addr(base)
        (*h).kind = KindHuge
        (*h).bytes = total
        (*h).cap = cap
        (*h).free_pages = Trunc[u64](extra)
    }
}

// HeaderOf finds the header for a real block p: just below p when align is
// at least a segment (the huge block is then segment-aligned itself), else
// at p's 4 MiB-aligned base.
HeaderOf(p: *u8, align: int): *SegHeader {
    unsafe "p is a block this heap returned" {
        if align >= SegBytes {
            return raw.PtrCast[u8, SegHeader](raw.Offset(p, -PageBytes))
        }
        return raw.FromAddr[SegHeader](raw.Addr(p) & ~(Trunc[uint](SegBytes) - 1))
    }
}

// AlignOk reports whether align is a power of two from 1 to MaxAlign: one
// unsigned compare refuses 0, a negative align and one past MaxAlign, and
// the mask the rest that are not powers of two.
AlignOk(align: int): bool {
    return Trunc[uint](align -% 1) < Trunc[uint](MaxAlign) && (align & (align -% 1)) == 0
}

/// HeapAlloc returns a block of at least size bytes aligned to align (a power
/// of two from 1 to MaxAlign, 1 GiB), or null when memory is exhausted or
/// align is not such a power of two; size <= 0 gives the dangling pointer
/// align when align < 4 MiB.
/// O(1) for a small block (8 KiB or less) from the carrier's magazine or the
/// shared cache; a large block (to 1 MiB) takes a run of free pages from the
/// span queues, O(pages of the run); a huge block (over 1 MiB, or aligned
/// past 4 KiB) is its own reservation, a few system calls. A new segment is
/// one 4 MiB reservation.
export HeapAlloc(var size: int, align: int): *u8 {
    if !AlignOk(align) {
        return raw.Null[u8]()
    }
    if size <= 0 {
        if align < SegBytes {
            unsafe "a dangling, aligned, never dereferenced pointer" {
                return raw.FromAddr[u8](Trunc[uint](align))
            }
        }
        size = 1
    }
    st := EnsureState()
    if align > 4096 || size > LargeMax {
        return HugeAlloc(size, align)
    }
    var n := size
    if align > n {
        n = align
    }
    unsafe "the cache, under its lock; m is this carrier's magazine" {
        hs := raw.Of(&(*st).hs)
        if n > SmallMax {
            Lock(&(*hs).lock)
            p := LargeAlloc(hs, n)
            Unlock(&(*hs).lock)
            return p
        }
        // The fast path: ClassIndex is SmallClassOf's computation with no loop at
        // a power-of-two align of 16 or less, then the magazine's pop inline.
        ci := ClassIndex(n, align)
        cid := CurrentCarrierOn(st, hs)
        if cid >= 0 {
            m := raw.Offset((*hs).mags, (cid << 5) +% ci)
            n0 := (*m).n
            if n0 > 0 {
                n1 := n0 -% 1
                (*m).n = n1
                return raw.Read(raw.Offset(raw.Of(&(*m).items[0]), int(n1)))
            }
            return MagAlloc(hs, m, ci)
        }
        Lock(&(*hs).lock)
        p := SmallAlloc(hs, ci)
        Unlock(&(*hs).lock)
        return p
    }
}

/// HeapResize says whether the block p can hold new bytes in place (the
/// AllocTable contract): true when new fits its class, its span's pages or
/// its reservation's capacity, false otherwise. A huge block whose
/// capacity new passes grows in place when its reservation has room: the
/// pages it needs are committed, and true; false, with nothing changed,
/// when the reservation is too small or the OS refuses the commit. A
/// dangling p cannot grow. A negative new is false for every p.
/// O(1) for every kind: it compares with the block's metadata, and only a
/// huge block's growth makes a system call, one commit; it moves and
/// allocates nothing.
export HeapResize(p: *u8, old: int, new: int, align: int): bool {
    if new < 0 {
        return false
    }
    if !Real(p) {
        return new <= 0
    }
    h := HeaderOf(p, align)
    unsafe "h is the header of p's segment or reservation" {
        if (*h).kind == KindHuge {
            return new <= (*h).cap || HugeGrow(h, p, new)
        }
        i := Trunc[int]((raw.Addr(p) & Trunc[uint](SegBytes - 1)) >> 16)
        m := raw.Of(&(*h).pages[i])
        return if (*m).class == SpanHead { new <= int((*m).span) * PageBytes } else { new <= int((*m).block) }
    }
}

/// HeapUsable is the size of the block HeapAlloc returned at p for this
/// align (db.sqlite asks it): its class size for a small block, the
/// span's whole pages for a large one, the committed capacity for a huge
/// one; 0 for the dangling pointer of a zero-size request. It is the bound
/// HeapResize grows to in place without a commit, read from the same
/// metadata, so every size from the request up to it is a valid old size
/// for HeapResize and HeapFree; a huge block's growth past it raises it.
/// HeapFree reads only p and align, never size: a caller that frees with
/// any size, or with HeapUsable's, frees the same block (this is
/// what lets std.libc serve malloc_usable_size and free(p) with no header).
/// Like HeapFree, it needs p live and the align of its allocation.
/// O(1); allocates nothing.
export HeapUsable(p: *u8, align: int): int {
    if !Real(p) {
        return 0
    }
    h := HeaderOf(p, align)
    unsafe "h is the header of p's segment or reservation, p live" {
        if (*h).kind == KindHuge {
            return (*h).cap
        }
        i := Trunc[int]((raw.Addr(p) & Trunc[uint](SegBytes - 1)) >> 16)
        m := raw.Of(&(*h).pages[i])
        return if (*m).class == SpanHead { int((*m).span) * PageBytes } else { int((*m).block) }
    }
}

/// HeapFree returns the block p to the heap. A dangling p returns at once,
/// reading nothing; the path is found from the block's own metadata, never
/// from size, so a block resized in place to 0 is still freed.
/// O(1) for a small block, O(pages) for a large span; a huge block's
/// reservation is released, one system call.
export HeapFree(p: *u8, size: int, align: int) {
    if !Real(p) {
        return
    }
    h := HeaderOf(p, align)
    unsafe "h is the header of p's segment or reservation" {
        if (*h).kind == KindHuge {
            extra := Trunc[int]((*h).free_pages)
            sys.Release(raw.FromAddr[u8]((*h).base), (*h).bytes)
            // Edge: other allocators can claim this spare after the release.
            _ = (*HS()).spare.Add(extra)
            return
        }
        st := R()
        hs := raw.Of(&(*st).hs)
        i := Trunc[int]((raw.Addr(p) & Trunc[uint](SegBytes - 1)) >> 16)
        m := raw.Of(&(*h).pages[i])
        // p is live and owned by the caller, so its page keeps its class
        // (a page is reassigned only once none of its blocks is in use),
        // and the class was written under the lock before p was handed
        // out: reading it here needs no lock.
        if (*m).class == SpanHead {
            Lock(&(*hs).lock)
            FreePages(hs, h, i, int((*m).span))
            Unlock(&(*hs).lock)
            return
        }
        cid := CurrentCarrierOn(st, hs)
        if cid >= 0 {
            // Edge: relaxed load checks owner hint; zero or matching carrier enters Mag.
            ow := (*m).owner.LoadOrd(0)
            if ow == Trunc[u32](cid +% 1) || ow == 0 {
                mg := raw.Offset((*hs).mags, (cid << 5) +% (int((*m).class) -% 1))
                // The push inline; MagFree initializes cap on first use or spills half back.
                n0 := (*mg).n
                if n0 < (*mg).cap {
                    raw.Write(raw.Offset(raw.Of(&(*mg).items[0]), int(n0)), p)
                    (*mg).n = n0 +% 1
                    return
                }
                MagFree(hs, mg, p)
                return
            }
        }
        FreeRemote(hs, m, p)
    }
}

/// ProcessHeap is the one Heap, whose table is HeapTable (or CountingTable
/// in a test build after TrackLeaks).
/// O(1); allocates nothing.
export ProcessHeap(): &Heap {
    st := EnsureState()
    unsafe "the RtState page lives for the whole process" {
        return &(*st).heap
    }
}

/// HeapSegments counts the segments of the shared cache, for the tests that
/// check that the heap does not grow across rounds (RT-HeapRemoteFree).
/// O(s) for the s segments, under the cache lock; allocates nothing.
export HeapSegments(): int {
    if raw.IsNull(R()) {
        return 0
    }
    hs := HS()
    var n := 0
    unsafe "the shared cache, under its lock" {
        Lock(&(*hs).lock)
        var s := (*hs).segs
        for !raw.IsNull(s) {
            n += 1
            s = (*s).next
        }
        Unlock(&(*hs).lock)
    }
    return n
}
