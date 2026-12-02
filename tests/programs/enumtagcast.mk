// Why: Cast[E](n) to an enum with a tag type judges n by the tag type's
// signed or unsigned bounds and by the declared discriminants, in a const
// evaluated at compile time exactly as in code that runs.
// What: Main prints one line per cast: its name, the value a const computed
// at compile time and the value of the same cast at run time.
// How: each const casts a number to an enum and widens the result back;
// each run-time value casts the same number passed through a function
// parameter, so nothing folds it.

enum S8: i8 {
    Zero
    Neg = -1
    Min = -128
}

enum S32: i32 {
    Lo = -100000
    Hi = 7
}

enum Sparse: u16 {
    A = 3
    B = 40000
}

const FromNeg: i64 = i64(Cast[S8](-1))
const FromMin: i64 = i64(Cast[S8](-128))
const FromI16: i64 = i64(Cast[S8](Cast[i16](-1)))
const FromWide: i64 = i64(Cast[S32](-100000))
const FromSparse: i64 = i64(Cast[Sparse](40000))
const IsNeg: bool = Cast[S8](-1) == S8.Neg
const FromF64: i64 = i64(Cast[S8](-1.5))
const FromF32: i64 = i64(Cast[Sparse](Cast[f32](3.0)))

ToS8(n: int): i64 {
    return i64(Cast[S8](n))
}

I16ToS8(n: i16): i64 {
    return i64(Cast[S8](n))
}

ToS32(n: int): i64 {
    return i64(Cast[S32](n))
}

ToSparse(n: int): i64 {
    return i64(Cast[Sparse](n))
}

F64ToS8(x: f64): i64 {
    return i64(Cast[S8](x))
}

F32ToSparse(x: f32): i64 {
    return i64(Cast[Sparse](x))
}

IsNegOf(n: int): bool {
    return Cast[S8](n) == S8.Neg
}

export Main(sys: &System): WriteError!void {
    try sys.Print("i8 -1 {c} {r}\n", (c: FromNeg, r: ToS8(-1)))
    try sys.Print("i8 -128 {c} {r}\n", (c: FromMin, r: ToS8(-128)))
    try sys.Print("i16 -1 to i8 {c} {r}\n", (c: FromI16, r: I16ToS8(-1)))
    try sys.Print("i32 {c} {r}\n", (c: FromWide, r: ToS32(-100000)))
    try sys.Print("u16 sparse {c} {r}\n", (c: FromSparse, r: ToSparse(40000)))
    try sys.Print("equal {c} {r}\n", (c: IsNeg, r: IsNegOf(-1)))
    try sys.Print("f64 -1.5 to i8 {c} {r}\n", (c: FromF64, r: F64ToS8(-1.5)))
    try sys.Print("f32 3 to u16 sparse {c} {r}\n", (c: FromF32, r: F32ToSparse(Cast[f32](3.0))))
}
