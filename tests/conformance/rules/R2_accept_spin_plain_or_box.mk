// verdict: ok
// rule: R2
// note: the twin of R2_reject_spin_borrow_then_fail: a Spin of a plain value cannot move a non-plain one, and a Box keeps its value behind a pointer that the caller's copy shares, and a generic struct holding its argument beside a Mutex[i32] is no cell: none of its own fields is a raw pointer or all atomic words, and the Mutex holds only a plain value
import std.atomic

error Full

PlainSpin(s: atomic.Spin[i32], room: bool): Full!i32 {
    var g := s.Lock()
    n := *g.Ref()
    g.Unlock()
    if !room {
        fail Full
    }
    return n
}

Boxed(b: Box[Res], a: &Alloc, room: bool): Full!void {
    Use(b.Ref())
    if !room {
        fail Full
    }
    b.Take(a).Close()
}

struct Srv[H] {
    h: H
    stats: Mutex[i32]
}

Peek[H](s: &Srv[H]) {}

Serve(s: Srv[Res], room: bool): Full!void {
    Peek(&s)
    if !room {
        fail Full
    }
    Srv(h, stats: _) := s
    h.Close()
}
