// verdict: reject E0901
// note: Cast[E](x) of a float that truncates to no discriminant of E panics at the cast in a compile-time evaluation, as at run time, even when nothing reads the result
enum Color: u8 {
    Red
    Green = 4
}

Keep(x: f64): int {
    _ = Cast[Color](x)
    return 1
}

const Bad: int = Keep(2.0) // <- E0901
