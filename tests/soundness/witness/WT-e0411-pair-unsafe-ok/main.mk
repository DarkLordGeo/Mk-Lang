// verdict: ok
// note: Pair[T] holds no cell of its own, so a shared borrow of a by-value Pair[X] changes no byte that X's own cells do not; X's only cell is a Spin of a plain value. Ok whether or not box is listed in unsafe_modules (WT-e0411-pair-safe-ok is the same program without it), so the verdict depends on no other module's unsafe permission
import box
import std.atomic

error Full

linear struct X {
    s: atomic.Spin[i32]
    id: int
}

Done(x: X) {
    X(s: _, id: _) := x
}

F(p: box.Pair[X], ok: bool): Full!void {
    _ = p.Peek()
    if !ok {
        fail Full
    }
    box.Pair(a) := p
    Done(a)
}

G(ok: bool): Full!void {
    p := box.Pair[X].New(X(s: atomic.Spin[i32].New(0), id: 1))
    onerr {
        box.Pair(a) := p
        Done(a)
    }
    try F(p, ok)
}
