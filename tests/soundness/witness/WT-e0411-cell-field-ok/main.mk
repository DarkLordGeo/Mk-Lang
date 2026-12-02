// verdict: ok
// note: the precision twins of WT-e0411-cell-field: a Word, an atomic word beside a plain count, borrowed before a failure; a TokCell behind a reference; and a by-value TokCell borrowed only after the last failure point
import cell

error Full

Bump(w: cell.Word, ok: bool): Full!void {
    _ = w.Bump()
    if !ok {
        fail Full
    }
}

ByRef(c: &cell.TokCell, ok: bool): Full!void {
    if t := c.Take() {
        cell.Spend(t)
    }
    if !ok {
        fail Full
    }
}

Late(c: cell.TokCell, ok: bool): Full!void {
    if !ok {
        fail Full
    }
    if t := c.Take() {
        cell.Spend(t)
    }
    Drop(c)
}

Drop(c: cell.TokCell) {
    if t := c.Into() {
        cell.Spend(t)
    }
}
