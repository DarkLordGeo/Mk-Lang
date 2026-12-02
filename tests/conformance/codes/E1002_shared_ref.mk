// verdict: reject E1002
// note: a dyn.SharedRef erases its object's type, but a const holding one is judged by the object's type: an atomic behind it would be emitted read-only, so the const is E1002 at its name, as a const holding the reference unerased is
import std.dyn
import std.atomic

MakeA(a: &Arena): &atomic.AtomicInt from a {
    c := a.Put(atomic.AtomicInt.New(1)) else {
        return MakeA(a)
    }
    return &*c
}

const R: dyn.SharedRef = dyn.SharedRef.Of(MakeA(EvalArena())) // <- E1002

Bump(): i64 {
    r := R
    a := r.Get[atomic.AtomicInt]()
    a.Store(5)
    return a.Load()
}
