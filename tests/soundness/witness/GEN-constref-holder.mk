// verdict: reject E1002
// Why: a dyn.SharedRef inside another const value is judged by its object's type as well.
// What: H holds a SharedRef of an AtomicInt in a plain struct field.
// How: the walk reaches the SharedRef's pointee through H's data and sees the atomic.
import std.dyn
import std.atomic

plain view struct Holder {
    r: dyn.SharedRef
    n: i64
}

MakeA(a: &Arena): &atomic.AtomicInt from a {
    c := a.Put(atomic.AtomicInt.New(1)) else {
        return MakeA(a)
    }
    return &*c
}

const H: Holder = Holder(r: dyn.SharedRef.Of(MakeA(EvalArena())), n: 1) // <- E1002

Bump(): i64 {
    h := H
    a := h.r.Get[atomic.AtomicInt]()
    a.Store(5)
    return a.Load() + h.n
}
