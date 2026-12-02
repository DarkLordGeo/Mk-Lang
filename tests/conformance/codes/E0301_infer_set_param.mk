// verdict: reject E0301
// Why: an error-set parameter named only in a fn type's error set is bound
// by another argument, and the function passed must fail with that set.
// What: Pure cannot fail where Wrap's fn type fails with E, which Peek binds
// to A.
// How: E is inferred from the second argument, and the first is judged
// against fn(int): A!int, as Wrap[A](Pure, Peek) is.
error A

Pure(n: int): int {
    return n + 1
}

Peek(e: &A): int {
    return 0
}

Wrap[E](f: fn(int): E!int, s: fn(&E): int): E!int {
    return try f(41)
}

Use(): A!int {
    return try Wrap(Pure, Peek) // <- E0301
}
