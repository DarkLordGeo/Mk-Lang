// Why: a match on a negative variant of an enum with a signed tag must take
// that variant's arm, and a checked cast of a float at or above 2^63 into a
// u64-tagged enum must keep the value, on every backend.
// What: Main prints the arm each match takes, the widened tags, and the
// variants Cast picks from f64 and f32 values.
// How: enums with i8, i16 and i32 tags and negative variants, one whose
// first variant carries a field, matched directly and through a struct field;
// an i64-tagged enum and Cast[Big] of 2^63 and 1.5 * 2^63, matched.

enum A: i8 {
    Zero
    Neg = -1
    Min = -128
}

enum B: i16 {
    Zero
    Neg = -1
    Min = -32768
}

enum C: i32 {
    Zero
    Neg = -1
    Min = -2147483648
}

enum D: i64 {
    Zero
    Neg = -1
    Min = -9223372036854775808
}

enum P: i8 {
    Some(x: i32)
    Neg = -1
    Min = -128
}

enum Big: u64 {
    Zero
    Quarter = 4611686018427387904
    Half = 9223372036854775808
    Most = 13835058055282163712
}

struct Box {
    pad: u8
    a: A
}

ArmA(e: A): int {
    match e {
        A.Zero { return 0 }
        A.Neg { return 1 }
        A.Min { return 2 }
    }
}

ArmB(e: B): int {
    match e {
        B.Zero { return 0 }
        B.Neg { return 1 }
        B.Min { return 2 }
    }
}

ArmC(e: C): int {
    match e {
        C.Zero { return 0 }
        C.Neg { return 1 }
        C.Min { return 2 }
    }
}

ArmD(e: D): int {
    match e {
        D.Zero { return 0 }
        D.Neg { return 1 }
        D.Min { return 2 }
    }
}

ArmP(e: P): int {
    match e {
        P.Some(x) { return int(x) }
        P.Neg { return 1 }
        P.Min { return 2 }
    }
}

ArmBig(e: Big): int {
    match e {
        Big.Zero { return 0 }
        Big.Quarter { return 1 }
        Big.Half { return 2 }
        Big.Most { return 3 }
    }
}

FromF64(x: f64): Big {
    return Cast[Big](x)
}

FromF32(x: f32): Big {
    return Cast[Big](x)
}

export Main(sys: &System): WriteError!void {
    a := ArmA(A.Neg) * 10 + ArmA(A.Min)
    b := ArmB(B.Neg) * 10 + ArmB(B.Min)
    c := ArmC(C.Neg) * 10 + ArmC(C.Min)
    d := ArmD(D.Neg) * 10 + ArmD(D.Min)
    p := ArmP(P.Neg) * 10 + ArmP(P.Min)
    cast := ArmA(Cast[A](-1)) * 10 + ArmA(Cast[A](-128))
    box := Box(pad: 7, a: A.Min)
    field := ArmA(box.a)
    wide := i64(A.Min) + i64(C.Neg)
    half := u64(FromF64(9223372036854775808.0))
    most := u64(FromF64(13835058055282163712.0))
    arm := ArmBig(FromF32(13835058055282163712.0))
    try sys.Print("{a} {b} {c} {d} {p} {cast} {field} {wide}\n", (a, b, c, d, p, cast, field, wide))
    try sys.Print("{half} {most} {arm}\n", (half, most, arm))
}
