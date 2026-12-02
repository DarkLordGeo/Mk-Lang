// Why: a generic fields loop nested in another generic fields loop is
// unrolled once per pair of fields, and every copy must see its own fields'
// names, types and values.
// What: Main prints the visits of nested generic fields loops: over one
// struct twice, over two type parameters, three deep, with continue and
// break at both depths, with a mut lockstep outer loop, around a slice
// loop, over records, beside concrete fields loops, over types with no
// visible field, and run by the compiler for a const.
// How: each function writes one line per innermost visit; the expected
// output is nestedfields.out.

struct P {
    export a: int
    export b: str
    export c: bool
}

struct Two {
    export u: u8
    export v: str
}

// Hidden has no exported field, so a generic fields loop over it visits none.
struct Hidden {
    h: int
}

struct Empty {}

struct Words {
    export ab: int
    export cde: str
}

// Weighed is Weigh run by the compiler; Main compares it with a run-time call.
const Weighed = Weigh(Words(ab: 1, cde: "z"), Words(ab: 2, cde: "y"))

// Weigh folds the lengths of every pair of names, in visiting order.
Weigh[A: Fields[Format] + Plain, B: Fields[Format] + Plain](x: A, y: B): int {
    var n := 0
    for k1, _ in fields(&x) {
        for k2, _ in fields(&y) {
            n = n * 31 + k1.Len() * 3 + k2.Len()
        }
    }
    return n
}

// Pairs visits every ordered pair of x's fields.
Pairs[A: Fields[Format] + Plain](w: mut Writer, x: A): WriteError!void {
    for k1, v1 in fields(&x) {
        for k2, v2 in fields(&x) {
            try w.Str(k1)
            try w.Str(".")
            try w.Str(k2)
            try w.Str("=")
            try v1.Format(w)
            try w.Str("/")
            try v2.Format(w)
            try w.Str("\n")
        }
    }
}

// Cross visits x's fields outside and y's fields inside.
Cross[A: Fields[Format] + Plain, B: Fields[Format] + Plain](w: mut Writer, x: A, y: B): WriteError!void {
    for k1, v1 in fields(&x) {
        for k2, v2 in fields(&y) {
            try w.Str(k1)
            try w.Str(":")
            try v1.Format(w)
            try w.Str(" ")
            try w.Str(k2)
            try w.Str(":")
            try v2.Format(w)
            try w.Str("\n")
        }
    }
}

// Triple nests three loops: x, then y, then x again.
Triple[A: Fields[Format] + Plain, B: Fields[Format] + Plain](w: mut Writer, x: A, y: B): WriteError!void {
    for k1, v1 in fields(&x) {
        for k2, v2 in fields(&y) {
            for k3, v3 in fields(&x) {
                try w.Str(k1)
                try w.Str(k2)
                try w.Str(k3)
                try w.Str(" ")
                try v1.Format(w)
                try v2.Format(w)
                try v3.Format(w)
                try w.Str("\n")
            }
        }
    }
}

// Skip continues the inner loop at b, breaks it at c, and breaks the outer
// loop after b.
Skip[A: Fields[Format] + Plain](w: mut Writer, x: A): WriteError!void {
    for k1, v1 in fields(&x) {
        for k2, v2 in fields(&x) {
            if k2 == "b" {
                continue
            }
            if k2 == "c" {
                break
            }
            try w.Str(k1)
            try w.Str(k2)
            try w.Str(" ")
            try v1.Format(w)
            try v2.Format(w)
            try w.Str("\n")
        }
        if k1 == "b" {
            break
        }
    }
}

// Count is how many innermost visits Pairs makes, with a slice loop inside.
Count[A: Fields[Format] + Plain](x: A, steps: []int): int {
    var n := 0
    for _, v1 in fields(&x) {
        for _, v2 in fields(&x) {
            for s in steps {
                n += s
            }
            _ = v1
            _ = v2
        }
    }
    return n
}

// Copy copies src into dst field by field, counting the fields of probe
// once per field it copies.
Copy[A: Fields[Plain] + Plain, B: Fields[Format] + Plain](dst: mut A, src: &A, probe: B): int {
    var n := 0
    for _, d, s in fields(mut dst, &src) {
        for _, v in fields(&probe) {
            _ = v
            n += 1
        }
        *d = *s
    }
    return n
}

// Concrete puts a generic fields loop inside a concrete one, and a concrete
// one inside a generic one.
Concrete[A: Fields[Format] + Plain](w: mut Writer, x: A): WriteError!void {
    t := Two(u: 9, v: "t")
    for k1, v1 in fields(&t) {
        for k2, v2 in fields(&x) {
            try w.Str(k1)
            try w.Str(k2)
            try w.Str(" ")
            try v1.Format(w)
            try v2.Format(w)
            try w.Str("\n")
        }
    }
    for k1, v1 in fields(&x) {
        for k2, v2 in fields(&t) {
            try w.Str(k1)
            try w.Str(k2)
            try w.Str(" ")
            try v1.Format(w)
            try v2.Format(w)
            try w.Str("\n")
        }
    }
}

export Main(sys: &System): WriteError!void {
    var w := sys.Stdout()
    p := P(a: 1, b: "x", c: true)
    two := Two(u: 7, v: "y")
    try w.Str("pairs\n")
    try Pairs(mut w, p)
    try w.Str("cross\n")
    try Cross(mut w, p, two)
    try w.Str("record\n")
    try Cross(mut w, (z: 3, y: "r"), (q: false))
    try w.Str("triple\n")
    try Triple(mut w, two, (k: 5))
    try w.Str("skip\n")
    try Skip(mut w, p)
    try w.Str("concrete\n")
    try Concrete(mut w, (m: 4))
    try w.Str("none\n")
    try Pairs(mut w, Hidden(h: 1))
    try Pairs(mut w, Empty())
    try Cross(mut w, p, Hidden(h: 2))
    try Cross(mut w, Empty(), p)
    try Triple(mut w, two, Empty())
    steps := [1, 10]
    c := Count(p, steps[..])
    c0 := Count(Empty(), steps[..])
    var dst := Two(u: 0, v: "")
    n := Copy(mut dst, &two, p)
    try sys.Print("count {c} {c0} copy {n} {u} {v}\n", (c: c, c0: c0, n: n, u: dst.u, v: dst.v))
    wr := Weigh(Words(ab: 3, cde: "x"), Words(ab: 4, cde: "w"))
    try sys.Print("weigh {a} {b}\n", (a: Weighed, b: wr))
}
