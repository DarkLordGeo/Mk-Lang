// verdict: ok
// note: the precision twins of WT-e0411-cell-wrapped: a Counter, an AtomicInt beside a plain count, borrowed before a failure; a LockCell behind a reference; a by-value LockCell borrowed only after the last failure point; and a struct holding an atomic.Spin[i32] beside a Tok, which is no cell of its own: the Spin is not all atomic words, and the cell inside it holds only a plain value
import cell
import std.atomic

error Full

Bump(c: cell.Counter, ok: bool): Full!void {
    _ = c.Hit()
    if !ok {
        fail Full
    }
}

ByRef(c: &cell.LockCell, ok: bool): Full!void {
    if t := c.Take() {
        cell.Spend(t)
    }
    if !ok {
        fail Full
    }
}

Late(c: cell.LockCell, ok: bool): Full!void {
    if !ok {
        fail Full
    }
    if t := c.Take() {
        cell.Spend(t)
    }
    Drop(c)
}

Drop(c: cell.LockCell) {
    if t := c.Into() {
        cell.Spend(t)
    }
}

linear struct Counted {
    stats: atomic.Spin[i32]
    t: cell.Tok
}

Hit(c: &Counted) {
    var g := c.stats.Lock()
    *g.Mut() += 1
    g.Unlock()
}

Served(c: Counted, ok: bool): Full!void {
    Hit(&c)
    if !ok {
        fail Full
    }
    Counted(stats: _, t) := c
    cell.Spend(t)
}
