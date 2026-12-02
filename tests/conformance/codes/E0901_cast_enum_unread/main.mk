// verdict: reject E0901
// note: Cast[E](n) of a number that is no discriminant of E panics at the cast in a compile-time evaluation, as at run time, even when nothing reads the result
enum Color: u8 {
    Red
    Green = 4
}

Keep(n: u8): int {
    _ = Cast[Color](n)
    return 1
}

const Bad: int = Keep(2) // <- E0901
