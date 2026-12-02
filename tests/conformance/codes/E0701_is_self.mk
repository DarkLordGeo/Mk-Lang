// verdict: reject E0701
// Why: `if T is X` where X holds T inside a constructor can never hold, and
// a narrowing of T to a type naming T would be followed forever.
// What: T tested against ?T, reached through an enclosing `if U is ?T`.
// How: X is read under the enclosing narrowing (U is ?T), so `if T is U`
// asks whether T is ?T, which no type argument meets.
Pick[T: Plain, U: Plain](x: T): int {
    if U is ?T {
        if T is U { // <- E0701
            return 1
        }
    }
    return 0
}
