// verdict: reject E0701
// Why: `if E is E!int` asks whether E is an error union whose set holds E
// itself, which no type argument is; a narrowing of E to it would name E
// inside its own error set.
// What: E tested against E!int.
// How: X names E in its error set, so the `is` is rejected and the branch
// is not read.
Probe[E](x: &E): int {
    if E is E!int { // <- E0701
        return 1
    }
    return 0
}
