// verdict: ok
// Why: the generator's const dyn.SharedRef form must stay accepted: a SharedRef of a plain const, and a copy of it, read back whole.
// What: R erases K, R2 copies R, Back reads R at compile time, and Read reads both at run time.
// How: the pointee carries K's type, so Get[i64] reads all eight bytes and no E1002 applies.
import std.dyn

const K: i64 = 0x0102030405060708
const R: dyn.SharedRef = dyn.SharedRef.Of(&K)
const R2: dyn.SharedRef = R
const Back: i64 = *R.Get[i64]()

Read(): i64 {
    r := R2
    return *r.Get[i64]() + *R.Get[i64]() + Back
}
