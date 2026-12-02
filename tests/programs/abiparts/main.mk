// Why: a value returned or passed in registers is spread back into memory part by part; a part
// whose offset is wrong, or a <2 x float> part that is dropped, loses data with no diagnostic.
// What: Main makes, passes and returns values whose register parts are not contiguous in memory
// (a 4-byte field alone in its eightbyte) or end in two f32s, plain and as E!T, on the ok and the
// error edge, from this module, from parts, through a generic and a become, and prints every field.
// How: every call is direct; k is the argument count (1), so nothing folds. Expected output:
// abiparts.out.

import parts

struct LV3 {
    a: f32
    b: f32
    c: f32
}

align(8) struct LAF {
    x: f32
}

struct LPF {
    a: f32
    b: LAF
}

error Late(a: f32, b: f32, c: f32)

LocalV3(k: int): parts.Bad!LV3 {
    if k < 0 {
        fail parts.Bad(at: k)
    }
    f := Cast[f32](k)
    return LV3(a: f + 0.5, b: f + 1.5, c: f + 2.5)
}

LocalPF(k: int): LPF {
    f := Cast[f32](k)
    return LPF(a: f + 0.25, b: LAF(x: f + 0.75))
}

LocalAF(k: int): parts.Bad!LAF {
    if k < 0 {
        fail parts.Bad(at: k)
    }
    return LAF(x: Cast[f32](k) + 0.5)
}

LocalLate(k: int): Late!void {
    if k > 0 {
        f := Cast[f32](k)
        fail Late(a: f + 0.5, b: f + 1.5, c: f + 2.5)
    }
}

Keep[T](v: T, k: int): parts.Bad!T {
    if k < 0 {
        fail parts.Bad(at: k)
    }
    return v
}

KeepGone[T](v: T, k: int): parts.Gone!T {
    if k < 0 {
        fail parts.Gone
    }
    return v
}

Spin(n: int, p: parts.PI, acc: i32): i32 {
    if n == 0 {
        return acc + p.a * 100 + p.b.x * 10000
    }
    become Spin(n - 1, p, acc + 1)
}

Echo[T](v: T): T {
    return v
}

export Main(sys: &System): WriteError!void {
    k := sys.args.Len()
    v := parts.MakeV3(3 * k) else {
        parts.V3(a: 0.0, b: 0.0, c: 0.0)
    }
    try sys.Print("v3 {a} {b} {c}\n", (a: v.a, b: v.b, c: v.c))
    p := parts.MakePF(4 * k)
    try sys.Print("pf {a} {b}\n", (a: p.a, b: p.b.x))
    q := parts.MakePI(5 * k)
    try sys.Print("pi {a} {b}\n", (a: q.a, b: q.b.x))
    af := parts.MakeAF(6 * k) else {
        parts.AF(x: 0.0)
    }
    ai := parts.MakeAI(7 * k) else {
        parts.AI(x: 0)
    }
    try sys.Print("af {a} ai {b}\n", (a: af.x, b: ai.x))
    w := parts.MakeW3(8 * k) else {
        parts.W3(x: 0, y: parts.AI(x: 0))
    }
    try sys.Print("w3 {a} {b}\n", (a: w.x, b: w.y.x))
    t := parts.MakeP3(9 * k)
    try sys.Print("p3 {a} {b} {c}\n", (a: t.a.x, b: t.b.x, c: t.c.x))
    parts.Check3(2 * k) else e {
        match e {
            parts.Pt3(a, b, c) {
                try sys.Print("pt3 {a} {b} {c}\n", (a, b, c))
            }
        }
    }
    bad := parts.MakeAI(-k) else e {
        match e {
            parts.Bad(at) {
                parts.AI(x: Cast[i32](at) * 100)
            }
        }
    }
    try sys.Print("bad {b}\n", (b: bad.x))
    taf := parts.TryAF(2 * k) else {
        parts.AF(x: 0.0)
    }
    tai := parts.TryAI(3 * k) else {
        parts.AI(x: 0)
    }
    tw := parts.TryW3(4 * k) else {
        parts.W3(x: 0, y: parts.AI(x: 0))
    }
    try sys.Print("try af {a} ai {b} w3 {c} {d}\n", (a: taf.x, b: tai.x, c: tw.x, d: tw.y.x))
    gone := parts.TryAI(-k) else {
        parts.AI(x: -1)
    }
    try sys.Print("gone {g}\n", (g: gone.x))
    tv := parts.TryV3(5 * k) else {
        parts.V3(a: 0.0, b: 0.0, c: 0.0)
    }
    try sys.Print("try v3 {a} {b} {c}\n", (a: tv.a, b: tv.b, c: tv.c))
    pv := parts.PairV3(6 * k) else {
        parts.V3(a: 0.0, b: 0.0, c: 0.0)
    }
    try sys.Print("pair v3 {a} {b} {c}\n", (a: pv.a, b: pv.b, c: pv.c))
    pe := parts.PairV3(-6 * k) else e {
        match e {
            parts.E2(a, b) {
                parts.V3(a: a, b: b, c: 0.0)
            }
        }
    }
    try sys.Print("pair e2 {a} {b}\n", (a: pe.a, b: pe.b))
    pa := parts.Pt3AF(7 * k) else {
        parts.AF(x: 0.0)
    }
    try sys.Print("pt3 af {a}\n", (a: pa.x))
    pb := parts.Pt3AF(-2 * k) else e {
        match e {
            parts.Pt3(a, b, c) {
                parts.AF(x: a + b * 10.0 + c * 100.0)
            }
        }
    }
    try sys.Print("pt3 af err {a}\n", (a: pb.x))
    kg := KeepGone(tv, k) else {
        parts.V3(a: 0.0, b: 0.0, c: 0.0)
    }
    try sys.Print("keep gone v3 {a} {b} {c}\n", (a: kg.a, b: kg.b, c: kg.c))
    try sys.Print("spin {s}\n", (s: Spin(4 * k, q, 0)))
    try sys.Print("sum pf {s}\n", (s: parts.SumPF(p, parts.MakePF(k))))
    try sys.Print("sum pi {s}\n", (s: parts.SumPI(q, parts.MakePI(k))))
    lv := LocalV3(3 * k) else {
        LV3(a: 0.0, b: 0.0, c: 0.0)
    }
    try sys.Print("local v3 {a} {b} {c}\n", (a: lv.a, b: lv.b, c: lv.c))
    lp := LocalPF(4 * k)
    try sys.Print("local pf {a} {b}\n", (a: lp.a, b: lp.b.x))
    la := LocalAF(6 * k) else {
        LAF(x: 0.0)
    }
    try sys.Print("local af {a}\n", (a: la.x))
    LocalLate(3 * k) else e {
        match e {
            Late(a, b, c) {
                try sys.Print("late {a} {b} {c}\n", (a, b, c))
            }
        }
    }
    gv := Keep(v, k) else {
        parts.V3(a: 0.0, b: 0.0, c: 0.0)
    }
    try sys.Print("keep v3 {a} {b} {c}\n", (a: gv.a, b: gv.b, c: gv.c))
    gp := Keep(p, k) else {
        parts.PF(a: 0.0, b: parts.AF(x: 0.0))
    }
    try sys.Print("keep pf {a} {b}\n", (a: gp.a, b: gp.b.x))
    gi := Keep(ai, k) else {
        parts.AI(x: 0)
    }
    try sys.Print("keep ai {a}\n", (a: gi.x))
    gw := Keep(w, k) else {
        parts.W3(x: 0, y: parts.AI(x: 0))
    }
    try sys.Print("keep w3 {a} {b}\n", (a: gw.x, b: gw.y.x))
    ep := Echo(p)
    try sys.Print("echo pf {a} {b}\n", (a: ep.a, b: ep.b.x))
    eq := Echo(q)
    try sys.Print("echo pi {a} {b}\n", (a: eq.a, b: eq.b.x))
}
