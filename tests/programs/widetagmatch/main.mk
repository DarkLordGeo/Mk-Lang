// Why: a match on an enum whose tag is 64 bits wide (i64, int, u64, uint)
// reads the tag as the discriminant as it is; every backend must compile it
// and take the arm of each variant, the extremes of the tag type included.
// What: Main prints, per enum, the arms its variants take as one number, then
// the arms taken through a struct field and from Cast of run-time values.
// How: one statement match per enum, one arm per variant returning the
// variant's index; the indexes are folded into decimal digits.

enum D: i64 {
    Zero
    Neg = -1
    Min = -9223372036854775808
    Max = 9223372036854775807
}

enum I: int {
    Zero
    Neg = -1
    Min = -9223372036854775808
    Max = 9223372036854775807
    Big = 4294967296
}

enum U: u64 {
    Zero
    One
    Half = 9223372036854775808
    Max = 18446744073709551615
}

enum V: uint {
    Zero
    One
    Half = 9223372036854775808
    Max = 18446744073709551615
}

struct Box {
    pad: u8
    d: D
    i: I
    u: U
    v: V
}

ArmD(e: D): int {
    match e {
        D.Zero { return 0 }
        D.Neg { return 1 }
        D.Min { return 2 }
        D.Max { return 3 }
    }
}

ArmI(e: I): int {
    match e {
        I.Zero { return 0 }
        I.Neg { return 1 }
        I.Min { return 2 }
        I.Max { return 3 }
        I.Big { return 4 }
    }
}

ArmU(e: U): int {
    match e {
        U.Zero { return 0 }
        U.One { return 1 }
        U.Half { return 2 }
        U.Max { return 3 }
    }
}

ArmV(e: V): int {
    match e {
        V.Zero { return 0 }
        V.One { return 1 }
        V.Half { return 2 }
        V.Max { return 3 }
    }
}

export Main(sys: &System): WriteError!void {
    d := ArmD(D.Zero) * 1000 + ArmD(D.Neg) * 100 + ArmD(D.Min) * 10 + ArmD(D.Max)
    i := ArmI(I.Zero) * 10000 + ArmI(I.Neg) * 1000 + ArmI(I.Min) * 100 + ArmI(I.Max) * 10 + ArmI(I.Big)
    u := ArmU(U.Zero) * 1000 + ArmU(U.One) * 100 + ArmU(U.Half) * 10 + ArmU(U.Max)
    v := ArmV(V.Zero) * 1000 + ArmV(V.One) * 100 + ArmV(V.Half) * 10 + ArmV(V.Max)
    try sys.Print("{d} {i} {u} {v}\n", (d, i, u, v))
    box := Box(pad: 7, d: D.Min, i: I.Neg, u: U.Max, v: V.Half)
    field := ArmD(box.d) * 1000 + ArmI(box.i) * 100 + ArmU(box.u) * 10 + ArmV(box.v)
    var dn: i64 = -1
    var ix: int = 9223372036854775807
    var un: u64 = 18446744073709551615
    var vn: uint = 9223372036854775808
    cast := ArmD(Cast[D](dn)) * 1000 + ArmI(Cast[I](ix)) * 100 + ArmU(Cast[U](un)) * 10 + ArmV(Cast[V](vn))
    try sys.Print("{field} {cast}\n", (field, cast))
}
