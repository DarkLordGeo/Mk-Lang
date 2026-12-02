// Why: a match on an E!T through a reference tests each arm against the
// referent as it is when that arm is tried; a guard that writes an err into
// it sends the match to the err arm, never to an ok arm reading the error's
// bits as a payload.
// What: Main prints one line per form (int and str payloads, err arms, a
// wildcard tail, a guard on an err arm, a mut parameter, a by-value copy),
// each run value beside the same function's compile-time value (a const).
// How: Flip and FlipStr swap an err Bad(code: 4096) into the referent and
// return false; every function returns an int that names the arm taken.

error Bad(code: int)

Get(n: int): Bad!int {
    if n < 0 {
        fail Bad(code: 4096)
    }
    return n
}

GetStr(n: int): Bad!str {
    if n < 0 {
        fail Bad(code: 4096)
    }
    return "hello"
}

Flip(r: mut (Bad!int)): bool {
    var w: Bad!int = Get(-1)
    k := w else { 0 }
    Swap[Bad!int](r, mut w)
    j := w else { 0 }
    return k + j > 100000
}

FlipStr(r: mut (Bad!str)): bool {
    var w: Bad!str = GetStr(-1)
    k := w else { "" }
    Swap[Bad!str](r, mut w)
    j := w else { "" }
    return k.Len() + j.Len() > 100000
}

ToOk(r: mut (Bad!int)): bool {
    var w: Bad!int = Get(7)
    k := w else { 0 }
    Swap[Bad!int](r, mut w)
    j := w else { 0 }
    return k + j > 100000
}

Int(x: int): int {
    var v: Bad!int = Get(x)
    pre := v else { 0 }
    r := mut v
    res := match r {
        ok(2) if Flip(r) { 100 }
        ok(n) { 1000 + *n }
        err(Bad(code)) { *code }
    }
    post := v else { -1 }
    return res + 0 * (pre + post)
}

Wild(x: int): int {
    var v: Bad!int = Get(x)
    pre := v else { 0 }
    r := mut v
    res := match r {
        ok(2) if Flip(r) { 100 }
        ok(n) { 1000 + *n }
        _ { 500 }
    }
    post := v else { -1 }
    return res + 0 * (pre + post)
}

Str(x: int): int {
    var v: Bad!str = GetStr(x)
    pre := v else { "" }
    r := mut v
    res := match r {
        ok(_) if FlipStr(r) { 100 }
        ok(s) { s.Len() }
        err(_) { 500 }
    }
    post := v else { "" }
    return res + 0 * (pre.Len() + post.Len())
}

ErrGuard(x: int): int {
    var v: Bad!int = Get(x)
    pre := v else { 0 }
    r := mut v
    res := match r {
        err(_) if ToOk(r) { 100 }
        ok(n) { 1000 + *n }
        err(Bad(code)) { *code }
    }
    post := v else { -1 }
    return res + 0 * (pre + post)
}

Param(r: mut (Bad!int)): int {
    match r {
        ok(2) if Flip(r) { return 100 }
        ok(n) { return 1000 + *n }
        err(_) { return 500 }
    }
}

ByParam(x: int): int {
    var v: Bad!int = Get(x)
    pre := v else { 0 }
    res := Param(mut v)
    post := v else { -1 }
    return res + 0 * (pre + post)
}

ByValue(x: int): int {
    var v: Bad!int = Get(x)
    pre := v else { 0 }
    res := match v {
        ok(2) if Flip(mut v) { 100 }
        ok(n) { 1000 + n }
        err(_) { 500 }
    }
    post := v else { -1 }
    return res + 0 * (pre + post)
}

const KInt: int = Int(2)
const KWild: int = Wild(2)
const KStr: int = Str(2)
const KErrGuard: int = ErrGuard(-1)
const KParam: int = ByParam(2)
const KByValue: int = ByValue(2)

export Main(sys: &System): WriteError!void {
    try sys.Print("int {a} {b} | {c}\n", (a: Int(2), b: Int(3), c: KInt))
    try sys.Print("wild {a} {b} | {c}\n", (a: Wild(2), b: Wild(-1), c: KWild))
    try sys.Print("str {a} | {b}\n", (a: Str(2), b: KStr))
    try sys.Print("errguard {a} {b} | {c}\n", (a: ErrGuard(-1), b: ErrGuard(4), c: KErrGuard))
    try sys.Print("param {a} | {b}\n", (a: ByParam(2), b: KParam))
    try sys.Print("byvalue {a} | {b}\n", (a: ByValue(2), b: KByValue))
}
