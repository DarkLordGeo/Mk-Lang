// verdict: reject E0701
// Why: a type parameter written as an error (`E!int`) is an error set in
// every instance, so `if E is int` can never hold, and narrowing E to int
// would put an int where an error set must be.
// What: E stands as the error set of a fn parameter and is tested against
// int.
// How: E's set position is found in the signature, so the `is` is
// rejected before the branch is read.
Attempt[E](f: fn(): E!int): int {
    if E is int { // <- E0701
        return 1
    }
    return 0
}
