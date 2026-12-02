// verdict: ok
// note: a SpinGuard is a raw pointer beside a [0]mut T marker, which holds no bytes, so it holds no value a shared borrow could move: a by-value guard read through Ref before a failure is no change, and the caller unlocks it on the error edge
import std.atomic

error Full

Read(g: atomic.SpinGuard[i32], ok: bool): Full!i32 {
    n := *g.Ref()
    if !ok {
        fail Full
    }
    g.Unlock()
    return n
}

Caller(s: &atomic.Spin[i32], ok: bool): Full!i32 {
    g := s.Lock()
    onerr g.Unlock()
    n := try Read(g, ok)
    return n
}
