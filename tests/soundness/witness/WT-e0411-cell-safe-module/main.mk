// verdict: reject E0411
// note: Locked[T] is a cell by its own fields, an atomic word beside an inline ?T, declared in a module that pkg.mk does not list in unsafe_modules. A shared borrow of a by-value Locked[Tok] before a failure is E0411 all the same: the rule reads the declaration, never the declaring module's unsafe permission, which no read records, so listing box in unsafe_modules or not cannot leave a cached verdict stale
import box

error Full

linear struct Tok {
    id: int
}

F(p: box.Locked[Tok], ok: bool): Full!void {
    _ = p.Busy() // <- E0411
    if !ok {
        fail Full
    }
    box.Locked(busy: _, v) := p
    if t := v {
        Tok(id: _) := t
    }
}
