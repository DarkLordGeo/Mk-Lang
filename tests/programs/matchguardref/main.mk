// Why: a match through a reference tests each arm against the referent as
// it is when that arm is tried, so a guard that writes the referent changes
// what the later arms see; a literal pattern (switched on) and the equal
// range pattern (compared in order) must pick the same arm.
// What: Main prints one line per form: the literal function, the range one,
// then both again as consts, which the compile-time evaluator computes.
// How: each guard writes the referent and fails (or passes, in Seen); every
// function returns a number naming the arm taken.

import live

enum E {
    A(n: int)
    B(s: str)
}

struct S {
    a: int
    b: int
}

Bump(c: mut int): bool {
    *c += 1
    return false
}

Three(c: mut int): bool {
    *c = 3
    return false
}

BumpSeen(c: mut int): bool {
    *c += 1
    return true
}

SomeThree(o: mut ?int): bool {
    *o = some(3)
    return false
}

ToNone(o: mut ?int): bool {
    *o = none
    return false
}

ToB(e: mut E): bool {
    *e = E.B(s: "hello")
    return false
}

BumpA(s: mut S): bool {
    s.a += 1
    return false
}

Lit(x: int): int {
    var v := x
    r := mut v
    match r {
        2 if Bump(r) { return 100 }
        2 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

LitRange(x: int): int {
    var v := x
    r := mut v
    match r {
        2 if Bump(r) { return 100 }
        2..3 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

Shared(x: int): int {
    var v := x
    match &v {
        2 if Three(mut v) { return 100 }
        2 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

SharedRange(x: int): int {
    var v := x
    match &v {
        2 if Three(mut v) { return 100 }
        2..3 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

Param(c: mut int): int {
    match c {
        2 if Bump(c) { return 100 }
        2 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

ParamRange(c: mut int): int {
    match c {
        2 if Bump(c) { return 100 }
        2..3 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

ByParam(x: int): int {
    var v := x
    return Param(mut v)
}

ByParamRange(x: int): int {
    var v := x
    return ParamRange(mut v)
}

Alt(x: int): int {
    var v := x
    r := mut v
    match r {
        2 | 4 if Bump(r) { return 100 }
        2 | 4 { return 200 }
        3 | 5 { return 300 }
        _ { return 400 }
    }
}

AltRange(x: int): int {
    var v := x
    r := mut v
    match r {
        2 | 4 if Bump(r) { return 100 }
        2..3 | 4..5 { return 200 }
        3 | 5 { return 300 }
        _ { return 400 }
    }
}

Opt(x: int): int {
    var o: ?int = some(x)
    r := mut o
    match r {
        some(2) if SomeThree(r) { return 100 }
        some(2) { return 200 }
        some(3) { return 300 }
        _ { return 400 }
    }
}

OptRange(x: int): int {
    var o: ?int = some(x)
    r := mut o
    match r {
        some(2) if SomeThree(r) { return 100 }
        some(2..3) { return 200 }
        some(3) { return 300 }
        _ { return 400 }
    }
}

Gone(x: int): int {
    var o: ?int = some(x)
    r := mut o
    match r {
        some(2) if ToNone(r) { return 100 }
        some(n) { return *n }
        none { return 500 }
    }
}

GoneRange(x: int): int {
    var o: ?int = some(x)
    r := mut o
    match r {
        some(2..3) if ToNone(r) { return 100 }
        some(n) { return *n }
        none { return 500 }
    }
}

Variant(x: int): int {
    var e := E.A(n: x)
    r := mut e
    match r {
        .A(n: 2) if ToB(r) { return 100 }
        .A(n) { return *n }
        .B(s) { return s.Len() }
    }
}

VariantRange(x: int): int {
    var e := E.A(n: x)
    r := mut e
    match r {
        .A(n: 2..3) if ToB(r) { return 100 }
        .A(n) { return *n }
        .B(s) { return s.Len() }
    }
}

Pair(x: int): int {
    var a := x
    var b := 7
    ra := mut a
    rb := mut b
    match ra, rb {
        2, 7 if Bump(ra) { return 100 }
        2, 7 { return 200 }
        3, 7 { return 300 }
        _, _ { return 400 }
    }
}

PairRange(x: int): int {
    var a := x
    var b := 7
    ra := mut a
    rb := mut b
    match ra, rb {
        2, 7 if Bump(ra) { return 100 }
        2..3, 7 { return 200 }
        3, 7 { return 300 }
        _, _ { return 400 }
    }
}

Struct(x: int): int {
    var s := S(a: x, b: 7)
    r := mut s
    match r {
        S(a: 2, b: _) if BumpA(r) { return 100 }
        S(a: 2, b: _) { return 200 }
        S(a: 3, b: _) { return 300 }
        _ { return 400 }
    }
}

StructRange(x: int): int {
    var s := S(a: x, b: 7)
    r := mut s
    match r {
        S(a: 2, b: _) if BumpA(r) { return 100 }
        S(a: 2..3, b: _) { return 200 }
        S(a: 3, b: _) { return 300 }
        _ { return 400 }
    }
}

Seen(x: int): int {
    var v := x
    r := mut v
    match r {
        2 if BumpSeen(r) { return 10 * *r }
        2 { return 200 }
        _ { return 400 }
    }
}

SeenRange(x: int): int {
    var v := x
    r := mut v
    match r {
        2..3 if BumpSeen(r) { return 10 * *r }
        2 { return 200 }
        _ { return 400 }
    }
}

ByValue(x: int): int {
    var v := x
    match v {
        2 if Three(mut v) { return 100 }
        2 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

ByValueRange(x: int): int {
    var v := x
    match v {
        2 if Three(mut v) { return 100 }
        2..3 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

const KLit: int = Lit(2)
const KLitRange: int = LitRange(2)
const KShared: int = Shared(2)
const KSharedRange: int = SharedRange(2)
const KParam: int = ByParam(2)
const KParamRange: int = ByParamRange(2)
const KAlt: int = Alt(4)
const KAltRange: int = AltRange(4)
const KOpt: int = Opt(2)
const KOptRange: int = OptRange(2)
const KGone: int = Gone(2)
const KGoneRange: int = GoneRange(2)
const KVariant: int = Variant(2)
const KVariantRange: int = VariantRange(2)
const KPair: int = Pair(2)
const KPairRange: int = PairRange(2)
const KStruct: int = Struct(2)
const KStructRange: int = StructRange(2)
const KSeen: int = Seen(2)
const KSeenRange: int = SeenRange(2)
const KByValue: int = ByValue(2)
const KByValueRange: int = ByValueRange(2)
const KCrossInt: int = live.Lit[int](2)
const KCrossStr: int = live.Lit[str](2)
const KCrossRange: int = live.Ranged(2)

export Main(sys: &System): WriteError!void {
    try sys.Print("lit {a} {b} | {c} {d}\n", (a: Lit(2), b: LitRange(2), c: KLit, d: KLitRange))
    try sys.Print("lit others {a} {b} {c} {d}\n", (a: Lit(3), b: LitRange(3), c: Lit(9), d: LitRange(9)))
    try sys.Print("shared {a} {b} | {c} {d}\n", (a: Shared(2), b: SharedRange(2), c: KShared, d: KSharedRange))
    try sys.Print("param {a} {b} | {c} {d}\n", (a: ByParam(2), b: ByParamRange(2), c: KParam, d: KParamRange))
    try sys.Print("alt {a} {b} | {c} {d}\n", (a: Alt(4), b: AltRange(4), c: KAlt, d: KAltRange))
    try sys.Print("opt {a} {b} | {c} {d}\n", (a: Opt(2), b: OptRange(2), c: KOpt, d: KOptRange))
    try sys.Print("gone {a} {b} | {c} {d}\n", (a: Gone(2), b: GoneRange(2), c: KGone, d: KGoneRange))
    try sys.Print("variant {a} {b} | {c} {d}\n", (a: Variant(2), b: VariantRange(2), c: KVariant, d: KVariantRange))
    try sys.Print("pair {a} {b} | {c} {d}\n", (a: Pair(2), b: PairRange(2), c: KPair, d: KPairRange))
    try sys.Print("struct {a} {b} | {c} {d}\n", (a: Struct(2), b: StructRange(2), c: KStruct, d: KStructRange))
    try sys.Print("seen {a} {b} | {c} {d}\n", (a: Seen(2), b: SeenRange(2), c: KSeen, d: KSeenRange))
    try sys.Print("byvalue {a} {b} | {c} {d}\n", (a: ByValue(2), b: ByValueRange(2), c: KByValue, d: KByValueRange))
    try sys.Print("cross {a} {b} {c} | {d} {e} {f}\n", (a: live.Lit[int](2), b: live.Lit[str](2), c: live.Ranged(2), d: KCrossInt, e: KCrossStr, f: KCrossRange))
}
