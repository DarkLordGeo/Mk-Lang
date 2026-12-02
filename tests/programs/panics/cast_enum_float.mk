// Why: a checked Cast[E](x) from a float panics at the cast at run time
// when x truncates to no discriminant of E, even when nothing reads the
// result; a const doing the same cast must fail the same way.
// What: Main casts 2.0, made from the argument count so nothing folds it,
// to an enum whose discriminants are 0 and 4, and drops the result.
// How: the program exits 101 with "panic: cast" at the cast.
enum Color: u8 {
    Red
    Green = 4
}

export Main(sys: &System): int {
    x := Cast[f64](sys.args.Len()) + 1.0
    _ = Cast[Color](x)
    return 0
}
