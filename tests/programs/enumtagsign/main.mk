// Why: a conversion of an enum with a signed tag type reads the tag
// sign-extended, in a const evaluated at compile time exactly as in code that
// runs; a zero-extended read is a silent wrong value.
// What: Main prints one line per conversion: its name, the value a const
// computed at compile time and the value the same expression has at run time.
// How: each const applies the conversion to a variant; each run-time value
// applies it to the same variant passed through a function parameter, so
// nothing folds it. Enums of i8, i16, i32, i64, int and u8 tags from module
// tags, one of this module, a generic struct's field, imported consts, an
// array length and a const bool cover the forms.

import tags

enum Local: i8 {
    A = -7
    B = 9
}

struct Box[T] {
    v: T
}

const W8: i64 = i64(tags.S8.Neg)
const W8Min: i64 = i64(tags.S8.Min)
const W8Max: i64 = i64(tags.S8.Max)
const W8Int: int = int(tags.S8.Neg)
const W8I16: i16 = i16(tags.S8.Min)
const W8F64: f64 = f64(tags.S8.Neg)
const W8Cast: i64 = Cast[i64](tags.S8.Neg)
const W8Neg: bool = i64(tags.S8.Neg) < 0
const W16: i64 = i64(tags.S16.Lo)
const W32: i64 = i64(tags.S32.Lo)
const W64: i64 = i64(tags.S64.Lo)
const WInt: int = int(tags.SInt.Lo)
const WU8: i64 = i64(tags.U8.Hi)
const WLocal: i64 = i64(Local.A)
const WBox: i64 = Unbox(Box[tags.S8](v: tags.S8.Min))
const Len: int = int(tags.S8.Neg) + 3

S8(e: tags.S8): i64 {
    return i64(e)
}

S8Int(e: tags.S8): int {
    return int(e)
}

S8I16(e: tags.S8): i16 {
    return i16(e)
}

S8F64(e: tags.S8): f64 {
    return f64(e)
}

S8Cast(e: tags.S8): i64 {
    return Cast[i64](e)
}

S8Neg(e: tags.S8): bool {
    return i64(e) < 0
}

S16(e: tags.S16): i64 {
    return i64(e)
}

S32(e: tags.S32): i64 {
    return i64(e)
}

S64(e: tags.S64): i64 {
    return i64(e)
}

SInt(e: tags.SInt): int {
    return int(e)
}

U8(e: tags.U8): i64 {
    return i64(e)
}

LocalOf(e: Local): i64 {
    return i64(e)
}

Unbox(b: Box[tags.S8]): i64 {
    return i64(b.v)
}

export Main(sys: &System): WriteError!void {
    xs: [Len]u8 = [0; Len]
    try sys.Print("i8 {c} {r}\n", (c: W8, r: S8(tags.S8.Neg)))
    try sys.Print("i8 min {c} {r}\n", (c: W8Min, r: S8(tags.S8.Min)))
    try sys.Print("i8 max {c} {r}\n", (c: W8Max, r: S8(tags.S8.Max)))
    try sys.Print("i8 int {c} {r}\n", (c: W8Int, r: S8Int(tags.S8.Neg)))
    try sys.Print("i8 i16 {c} {r}\n", (c: W8I16, r: S8I16(tags.S8.Min)))
    try sys.Print("i8 f64 {c} {r}\n", (c: W8F64, r: S8F64(tags.S8.Neg)))
    try sys.Print("i8 cast {c} {r}\n", (c: W8Cast, r: S8Cast(tags.S8.Neg)))
    try sys.Print("i8 below zero {c} {r}\n", (c: W8Neg, r: S8Neg(tags.S8.Neg)))
    try sys.Print("i16 {c} {r}\n", (c: W16, r: S16(tags.S16.Lo)))
    try sys.Print("i32 {c} {r}\n", (c: W32, r: S32(tags.S32.Lo)))
    try sys.Print("i64 {c} {r}\n", (c: W64, r: S64(tags.S64.Lo)))
    try sys.Print("int {c} {r}\n", (c: WInt, r: SInt(tags.SInt.Lo)))
    try sys.Print("u8 {c} {r}\n", (c: WU8, r: U8(tags.U8.Hi)))
    try sys.Print("local {c} {r}\n", (c: WLocal, r: LocalOf(Local.A)))
    try sys.Print("generic field {c} {r}\n", (c: WBox, r: Unbox(Box[tags.S8](v: tags.S8.Min))))
    try sys.Print("imported i8 {c} {r}\n", (c: tags.Neg8, r: S8(tags.S8.Neg)))
    try sys.Print("imported i16 {c} {r}\n", (c: tags.Lo16, r: int(S16(tags.S16.Lo))))
    try sys.Print("array length {c} {r}\n", (c: xs.Len(), r: S8Int(tags.S8.Neg) + 3))
}
