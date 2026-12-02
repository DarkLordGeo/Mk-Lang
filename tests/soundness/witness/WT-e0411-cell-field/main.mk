// verdict: reject E0411
// note: TokCell is no generic: an atomic word beside an inline ?Tok, whose Take moves the Tok out through a shared borrow. F borrows its by-value TokCell, spends the Tok and then fails, so the caller's onerr spends it again (a double free for a heap resource). E0411 at the borrow, also for a TokCell in a struct, an array and an optional
import cell

error Full

F(c: cell.TokCell, ok: bool): Full!void {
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
    c := cell.TokCell.New(cell.Tok(id: 1))
    onerr {
        if t := c.Into() {
            cell.Spend(t)
        }
    }
    try F(c, ok)
}

Drop(c: cell.TokCell) {
    if t := c.Into() {
        cell.Spend(t)
    }
}

struct Held {
    n: int
    c: cell.TokCell
}

InStruct(h: Held, ok: bool): Full!void {
    if t := h.c.Take() { // <- E0411
        cell.Spend(t)
    }
    if !ok {
        fail Full
    }
    Held(n: _, c) := h
    Drop(c)
}

InArray(a: [2]cell.TokCell, ok: bool): Full!void {
    if t := a[1].Take() { // <- E0411
        cell.Spend(t)
    }
    if !ok {
        fail Full
    }
    [x, y] := a
    Drop(x)
    Drop(y)
}

InOptional(o: ?cell.TokCell, ok: bool): Full!void {
    if c := &o { // <- E0411
        if t := c.Take() {
            cell.Spend(t)
        }
    }
    if !ok {
        fail Full
    }
    if c := o {
        Drop(c)
    }
}
