// verdict: ok
// note: WT-e0411-pair-unsafe-ok with box not listed in unsafe_modules: the same verdict, since a cell is judged from the type's own fields, not from the permission of the module that declares it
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
