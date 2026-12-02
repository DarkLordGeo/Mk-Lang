// verdict: reject E0701
// Why: a type parameter its declaration writes as an error is an error set
// in every instance, so a type argument that is no set gives the
// declaration no instance.
// What: W and Attempt write E as an error; a type expression and a call's
// brackets give it int.
// How: each argument is judged against the declaration when it is read,
// and the type or the call is not built.
error A

struct W[E] {
    f: fn(): E!int
}

Attempt[E](f: fn(): E!int): int {
    return 0
}

Two(): int {
    return 2
}

F(): int {
    w: ?W[int] = none // <- E0701
    _ = w
    return Attempt[int](Two) // <- E0701
}
