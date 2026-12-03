// verdict: reject E0701
// Why: a failed const cannot supply a type argument.
// What: a named type uses the failed const in two function bodies.
// How: evaluating the const needs a generic instance that has no body.

import lib

const Bad: int = lib.Outer(1) // <- E0701

struct Buf[const N: int] {
    data: [N]int
}

Use() {
    var b: Buf[Bad]
    _ = b
}

UseGeneric[T: Plain]() {
    var b: [2]Buf[Bad]
    _ = b
}
