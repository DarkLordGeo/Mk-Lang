// verdict: reject E1002
// Why: a dyn.SharedRef erases its object's type, but a const's data is read-only, so a const holding one is judged by the object's type.
// What: R erases an AtomicInt made in the evaluation arena; emitted read-only, its Store would fault.
// How: the const's pointee carries the type its key names, so E1002 sees the atomic.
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
