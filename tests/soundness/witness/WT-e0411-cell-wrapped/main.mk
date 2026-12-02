// verdict: reject E0411
// note: the cells of WT-e0411-cell-field with the lock word inside another type: a struct of one raw.Atomic, atomic.AtomicBool and atomic.Atomic[u32], each a type whose bytes are all atomic words. F borrows its by-value cell, spends the Tok it takes out and then fails, so the caller's onerr spends it again. E0411 at each borrow
import cell

error Full

F(c: cell.LockCell, ok: bool): Full!void {
    if t := c.Take() { // <- E0411
        cell.Spend(t)
    }
    if !ok {
        fail Full
    }
    if t := c.Into() {
        cell.Spend(t)
    }
}

G(ok: bool): Full!void {
    c := cell.LockCell.New(cell.Tok(id: 1))
    onerr {
        if t := c.Into() {
            cell.Spend(t)
        }
    }
    try F(c, ok)
}

Flag(c: cell.FlagCell, ok: bool): Full!void {
    if t := c.Take() { // <- E0411
        cell.Spend(t)
    }
    if !ok {
        fail Full
    }
    if t := c.Into() {
        cell.Spend(t)
    }
}

Word(c: cell.WordCell, ok: bool): Full!void {
    if t := c.Take() { // <- E0411
        cell.Spend(t)
    }
    if !ok {
        fail Full
    }
    if t := c.Into() {
        cell.Spend(t)
    }
}
