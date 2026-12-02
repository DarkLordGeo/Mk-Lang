// Why: a payload-free enum whose tag type is 64 bits wide (u64, i64, int,
// uint) keeps its tag in a 64-bit register, so reading its discriminant for
// a match needs no widening; every path that reads or converts such a tag
// must compile and give the declared values.
// What: matches over u64, i64 (negative tags included), int and uint tagged
// enums, directly, through a generic, inside a struct, an optional and an
// array, at compile time (consts) and at run time; conversions to the tag
// type and back with Cast; equality.
// How: each function's result is printed; the .out holds the values the
// declarations fix, the same on every target and profile.

enum Wide: u64 {
    Zero
    Mid = 0x1_0000_0000
    Top = 0xFFFF_FFFF_FFFF_FFFE
    Max = 0xFFFF_FFFF_FFFF_FFFF
}

enum Neg: i64 {
    Min = -9_223_372_036_854_775_808
    MinusOne = -1
    Zero = 0
    Big = 9_223_372_036_854_775_807
}

enum Word: int {
    Low = -5
    High = 1_000_000_000_000
}

enum UWord: uint {
    A = 7
    B = 0x8000_0000_0000_0000
}

struct Holder {
    pad: u8
    w: Wide
    n: Neg
}

WideName(w: Wide): int {
    return match w {
        .Zero { 0 }
        .Mid { 1 }
        .Top { 2 }
        .Max { 3 }
    }
}

NegName(n: Neg): int {
    return match n {
        .Min { 10 }
        .MinusOne { 11 }
        .Zero { 12 }
        .Big { 13 }
    }
}

WordName(w: Word): int {
    return match w {
        .Low { 20 }
        .High { 21 }
    }
}

UWordName(u: UWord): int {
    return match u {
        .A { 30 }
        .B { 31 }
    }
}

// OnlyMinusOne matches one variant and leaves the rest to the default arm.
OnlyMinusOne(n: Neg): bool {
    return match n {
        .MinusOne { true }
        _ { false }
    }
}

Pick[T](x: T, w: Wide): T {
    return match w {
        .Top { x }
        _ { x }
    }
}

const AllOnes: u64 = 0xFFFF_FFFF_FFFF_FFFF
const ConstWide = WideName(Wide.Top)
const ConstNeg = NegName(Neg.Min)
const ConstMinusOne = NegName(Neg.MinusOne)
const ConstBack = u64(Cast[Wide](AllOnes))

export Main(sys: &System): WriteError!void {
    ws := [Wide.Zero, Wide.Mid, Wide.Top, Wide.Max]
    for w in ws {
        a := WideName(w)
        b := u64(w)
        try sys.Print("wide {a} {b}\n", (a, b))
    }
    ns := [Neg.Min, Neg.MinusOne, Neg.Zero, Neg.Big]
    for n in ns {
        a := NegName(n)
        b := i64(n)
        c := OnlyMinusOne(n)
        try sys.Print("neg {a} {b} {c}\n", (a, b, c))
    }
    lo := WordName(Word.Low)
    hi := WordName(Word.High)
    lov := int(Word.Low)
    try sys.Print("word {lo} {hi} {lov}\n", (lo, hi, lov))
    ua := UWordName(UWord.A)
    ub := UWordName(UWord.B)
    ubv := uint(UWord.B)
    try sys.Print("uword {ua} {ub} {ubv}\n", (ua, ub, ubv))

    h := Holder(pad: 1, w: Wide.Max, n: Neg.MinusOne)
    hw := WideName(h.w)
    hn := NegName(h.n)
    try sys.Print("holder {hw} {hn}\n", (hw, hn))

    opt: ?Neg = some(Neg.Min)
    var on := -1
    if n := opt {
        on = NegName(n)
    }
    try sys.Print("optional {on}\n", (on,))

    from_wide := WideName(Cast[Wide](AllOnes))
    from_neg := NegName(Cast[Neg](-9_223_372_036_854_775_808))
    from_i32 := NegName(Cast[Neg](i32(-1)))
    from_word := WordName(Cast[Word](-5))
    try sys.Print("cast {from_wide} {from_neg} {from_i32} {from_word}\n", (from_wide, from_neg, from_i32, from_word))

    p := Pick[int](42, Wide.Top)
    eq := Neg.MinusOne == Cast[Neg](-1)
    ne := Wide.Top != Wide.Max
    try sys.Print("misc {p} {eq} {ne}\n", (p, eq, ne))

    try sys.Print("const {ConstWide} {ConstNeg} {ConstMinusOne} {ConstBack}\n", (ConstWide, ConstNeg, ConstMinusOne, ConstBack))
}
