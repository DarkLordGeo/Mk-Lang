// Why: the window thread frees a window's record, ring, IME text and RPC
// packets after the caller is done with the window, so none of that memory
// may come from an allocator whose loan ended when the caller let go.
// What: tests that Close, a cancelled Open, and a Surface outliving its Window
// after a monitor query make no call on the caller's heap afterwards.
// How: a heap over a recording table forwards to the process heap and counts
// the calls made after the test marks the caller done; each case then waits
// until every WindowRec is freed and expects no such call.

import std.atomic
import std.core
import std.raw
import std.rt
import std.time

var HrDone: atomic.Atomic[u32] = atomic.Atomic[u32].New(0)
var HrLate: atomic.Atomic[u32] = atomic.Atomic[u32].New(0)

HrNote() {
    if HrDone.Load(atomic.Acquire) != 0 {
        _ = HrLate.FetchAdd(1, atomic.AcqRel)
    }
}

HrAlloc(ctx: *u8, size: int, align: int): *u8 {
    _ = ctx
    HrNote()
    return core.AllocBytes(rt.ProcessHeap().Alloc(), size, align)
}

HrResize(ctx: *u8, p: *u8, old: int, new: int, align: int): bool {
    _ = ctx
    HrNote()
    return core.ResizeBytes(rt.ProcessHeap().Alloc(), p, old, new, align)
}

HrFree(ctx: *u8, p: *u8, size: int, align: int) {
    _ = ctx
    HrNote()
    core.FreeBytes(rt.ProcessHeap().Alloc(), p, size, align)
}

const HrTable = core.AllocTable(alloc: HrAlloc, resize: HrResize, free: HrFree)

HrOptions(title: str): WindowOptions {
    return WindowOptions(
        title: title,
        width: 96,
        height: 64,
        resizable: true,
        fullscreen: Fullscreen.Windowed,
        visible: false,
        events: 64,
        sealed: 0,
    )
}

// HrSettle waits until the window thread freed every WindowRec.
HrSettle(io: Io) {
    for _ in 0..1000 {
        if LiveWindowRecs.Load(atomic.Acquire) == 0 {
            return
        }
        io.Sleep(time.Millis(2)) else { return }
    }
}

test "Close makes no call on the caller's heap once the caller let go" (sys: &System) {
    if Target.os != core.Os.Windows {
        return
    }
    var h := core.MakeHeap(raw.Null[u8](), raw.Of(&HrTable))
    HrLate.Store(0, atomic.Release)
    for _ in 0..8 {
        HrDone.Store(0, atomic.Release)
        w := try Open(&h, sys.io, HrOptions("mk-hr-close"))
        w.SetTitle("mk-hr-close-2") else {}
        HrDone.Store(1, atomic.Release)
        w.Close()
        HrSettle(sys.io)
    }
    HrDone.Store(0, atomic.Release)
    Assert(LiveWindowRecs.Load(atomic.Acquire) == 0)
    Assert(HrLate.Load(atomic.Acquire) == 0)
}

HrOpenCanceled(h: &Heap, io: Io): bool {
    w := Open(h, io, HrOptions("mk-hr-cancel")) else e {
        match e {
            Canceled { return true }
            _ { return false }
        }
    }
    w.Close()
    return true
}

test "A cancelled Open makes no call on the caller's heap once it returned" (sys: &System) {
    if Target.os != core.Os.Windows {
        return
    }
    var h := core.MakeHeap(raw.Null[u8](), raw.Of(&HrTable))
    // Start the window thread first, so each Open below gets as far as the
    // request before its scope's cancel stops the wait.
    try EnsureWindowThread(sys.io)
    HrLate.Store(0, atomic.Release)
    for _ in 0..16 {
        HrDone.Store(0, atomic.Release)
        var ok := false
        scope sc := sys.io.Scope() {
            sc.Cancel()
            ok = HrOpenCanceled(&h, sys.io)
        }
        HrDone.Store(1, atomic.Release)
        Assert(ok)
        HrSettle(sys.io)
    }
    HrDone.Store(0, atomic.Release)
    Assert(LiveWindowRecs.Load(atomic.Acquire) == 0)
    Assert(HrLate.Load(atomic.Acquire) == 0)
}

test "A monitor query and a Surface past Close make no late call on the caller's heap" (sys: &System) {
    if Target.os != core.Os.Windows {
        return
    }
    var h := core.MakeHeap(raw.Null[u8](), raw.Of(&HrTable))
    HrLate.Store(0, atomic.Release)
    HrDone.Store(0, atomic.Release)
    w := try Open(&h, sys.io, HrOptions("mk-hr-rpc"))
    _ = w.MonitorInfo(sys.io) else {}
    surf := w.Surface() else e {
        w.Close()
        fail e
    }
    HrDone.Store(1, atomic.Release)
    w.Close()
    surf.Close()
    HrSettle(sys.io)
    HrDone.Store(0, atomic.Release)
    Assert(LiveWindowRecs.Load(atomic.Acquire) == 0)
    Assert(HrLate.Load(atomic.Acquire) == 0)
}
