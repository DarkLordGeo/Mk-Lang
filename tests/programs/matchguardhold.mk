// Why: a guarded arm that binds through a reference holds its bindings'
// loans until the guard ends; guards that read those bindings, or ignore
// them, still run and pick the same arms on every backend and in the
// evaluator.
// What: Main prints one line per shape (an enum payload, some(n), ok(n) and
// err(Bad(code)) of an E!T, alternatives, a struct field shorthand, a whole
// binding, match &v, a mut parameter), each run value beside the same
// function's compile-time value (a const).
// How: each function takes a guard that reads the binding and one that does
// not (Yes and No return a fixed bool); its int names the arm taken and the
// value bound.

error Bad(code: int)

enum E {
    A(n: int)
    B(s: str)
    C(n: int)
}

struct S {
    a: int
    b: int
}

Yes(): bool {
    return true
}

No(): bool {
    return false
}

Get(n: int): Bad!int {
    if n < 0 {
        fail Bad(code: 0 - n)
    }
    return n
}

Kind(e: mut E): int {
    return match e {
        .A(n) { *n }
        .B(s) { 100 + s.Len() }
        .C(n) { 200 + *n }
    }
}

Enum(x: int): int {
    var e := E.A(n: x)
    r := mut e
    match r {
        .A(n) if *n > 5 { return 1000 + *n }
        .A(n) if No() { return 2000 + *n }
        .A(n) { return 3000 + *n }
        .B(s) { return s.Len() }
        .C(n) { return *n }
    }
}

Some(x: int): int {
    var o: ?int = some(x)
    r := mut o
    match r {
        some(n) if *n > 5 { return 1000 + *n }
        some(n) if Yes() { return 2000 + *n }
        some(_) { return 3 }
        none { return 4 }
    }
}

Result(x: int): int {
    var v: Bad!int = Get(x)
    pre := v else { 0 }
    r := mut v
    res := match r {
        ok(n) if *n > 5 { 1000 + *n }
        ok(n) if No() { 2000 + *n }
        ok(n) { 3000 + *n }
        err(Bad(code)) if *code > 5 { 4000 + *code }
        err(Bad(code)) if Yes() { 5000 + *code }
        err(_) { 6 }
    }
    post := v else { 0 }
    return res + 0 * (pre + post)
}

Alts(x: int): int {
    var e := E.C(n: x)
    r := mut e
    match r {
        .A(n) | .C(n) if *n > 5 { return 1000 + *n }
        .A(n) | .C(n) if Yes() { return 2000 + *n }
        .A(n: _) | .C(n: _) { return 3 }
        .B(s) { return s.Len() }
    }
}

Shorthand(x: int): int {
    var s := S(a: x, b: 2)
    r := mut s
    match r {
        S(a, b: 2) if *a > 5 { return 1000 + *a }
        S(a, b: _) if No() { return 2000 + *a }
        S(a, b) { return 3000 + *a + *b }
    }
}

Whole(x: int): int {
    var e := E.C(n: x)
    r := mut e
    match r {
        .A(n) if *n > 5 { return 1000 + *n }
        w if Yes() { return 2000 + Kind(w) }
        w { return 3000 + Kind(w) }
    }
}

Shared(x: int): int {
    var e := E.A(n: x)
    match &e {
        .A(n) if *n > 5 { return 1000 + *n }
        .A(n) if Yes() { return 2000 + *n }
        .B(s) { return s.Len() }
        .A(n: _) | .C(n: _) { return 3 }
    }
}

Param(e: mut E): int {
    match e {
        .B(s) if s.Len() > 5 { return 1000 + s.Len() }
        .B(s) if No() { return 2000 + s.Len() }
        .B(s) { return 3000 + s.Len() }
        .A(n) | .C(n) { return *n }
    }
}

ByParam(t: str): int {
    var e := E.B(s: t)
    return Param(mut e)
}

const KEnum: int = Enum(7)
const KSome: int = Some(2)
const KResult: int = Result(-9)
const KAlts: int = Alts(3)
const KShorthand: int = Shorthand(4)
const KWhole: int = Whole(5)
const KShared: int = Shared(1)
const KParam: int = ByParam("hello world")

export Main(sys: &System): WriteError!void {
    try sys.Print("enum {a} {b} | {c}\n", (a: Enum(7), b: Enum(2), c: KEnum))
    try sys.Print("some {a} {b} | {c}\n", (a: Some(9), b: Some(2), c: KSome))
    try sys.Print("result {a} {b} {c} {d} | {e}\n", (a: Result(8), b: Result(1), c: Result(-9), d: Result(-2), e: KResult))
    try sys.Print("alts {a} {b} | {c}\n", (a: Alts(8), b: Alts(3), c: KAlts))
    try sys.Print("shorthand {a} {b} | {c}\n", (a: Shorthand(9), b: Shorthand(4), c: KShorthand))
    try sys.Print("whole {a} {b} | {c}\n", (a: Whole(9), b: Whole(5), c: KWhole))
    try sys.Print("shared {a} {b} | {c}\n", (a: Shared(6), b: Shared(1), c: KShared))
    try sys.Print("param {a} {b} | {c}\n", (a: ByParam("hello world"), b: ByParam("hi"), c: KParam))
}
