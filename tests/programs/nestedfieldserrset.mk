// Why: Format on an error set of several members is rewritten into a switch
// on the error's code, and a generic fields loop's unrolled copies must
// each get that rewrite exactly once, at every depth.
// What: Main formats error-set values from generic fields loops: as the
// outer, middle or inner loop's field, as a parameter formatted inside one,
// two or three loops, with one or several fields at each depth.
// How: each function writes one line per innermost visit; the expected
// output is nestedfieldserrset.out.

error Bad
error Worse(n: int)

// Pick fails with Bad for 0, with Worse for a positive n.
Pick(n: int): (Bad | Worse)!int {
    if n == 0 {
        fail Bad
    }
    if n > 0 {
        fail Worse(n: n)
    }
    return n
}

// Cross formats x's field outside and y's field inside.
Cross[A: Fields[Format] + Plain, B: Fields[Format] + Plain](w: mut Writer, x: A, y: B): WriteError!void {
    for k1, v1 in fields(&x) {
        for k2, v2 in fields(&y) {
            try w.Str(k1)
            try w.Str("=")
            try v1.Format(w)
            try w.Str(" ")
            try w.Str(k2)
            try w.Str("=")
            try v2.Format(w)
            try w.Str("\n")
        }
    }
}

// Triple formats one field from each of three nested loops.
Triple[A: Fields[Format] + Plain, B: Fields[Format] + Plain, C: Fields[Format] + Plain](w: mut Writer, x: A, y: B, z: C): WriteError!void {
    for _, v1 in fields(&x) {
        for _, v2 in fields(&y) {
            for _, v3 in fields(&z) {
                try v1.Format(w)
                try w.Str(" ")
                try v2.Format(w)
                try w.Str(" ")
                try v3.Format(w)
                try w.Str("\n")
            }
        }
    }
}

// Mixed formats e once per field of x.
Mixed[A: Fields[Format] + Plain, E: Format + Plain](w: mut Writer, x: A, e: E): WriteError!void {
    for k1, _ in fields(&x) {
        try w.Str(k1)
        try w.Str(" ")
        try e.Format(w)
        try w.Str("\n")
    }
}

// Mixed2 formats e once per pair of fields of x and y.
Mixed2[A: Fields[Format] + Plain, B: Fields[Format] + Plain, E: Format + Plain](w: mut Writer, x: A, y: B, e: E): WriteError!void {
    for k1, _ in fields(&x) {
        for k2, _ in fields(&y) {
            try w.Str(k1)
            try w.Str(k2)
            try w.Str(" ")
            try e.Format(w)
            try w.Str("\n")
        }
    }
}

// Mixed3 formats e once per triple of fields of x, y and z.
Mixed3[A: Fields[Format] + Plain, B: Fields[Format] + Plain, C: Fields[Format] + Plain, E: Format + Plain](w: mut Writer, x: A, y: B, z: C, e: E): WriteError!void {
    for k1, _ in fields(&x) {
        for k2, _ in fields(&y) {
            for k3, _ in fields(&z) {
                try w.Str(k1)
                try w.Str(k2)
                try w.Str(k3)
                try w.Str(" ")
                try e.Format(w)
                try w.Str("\n")
            }
        }
    }
}

export Main(sys: &System): WriteError!void {
    var w := sys.Stdout()
    r := Pick(1) else e {
        f := Pick(0) else g {
            try w.Str("outer\n")
            try Cross(mut w, (e: e), (a: 1))
            try Cross(mut w, (e: e), (a: 1, b: 2))
            try Cross(mut w, (e: e, g: g), (a: 1, b: 2))
            try w.Str("inner\n")
            try Cross(mut w, (a: 1, b: 2), (e: e))
            try Cross(mut w, (a: 1), (e: e, g: g))
            try w.Str("both\n")
            try Cross(mut w, (e: e), (g: g))
            try w.Str("triple\n")
            try Triple(mut w, (e: e), (a: 1), (b: 2))
            try Triple(mut w, (a: 1), (e: e, g: g), (b: 2))
            try Triple(mut w, (a: 1), (b: 2), (g: g))
            try Triple(mut w, (e: e), (g: g), (e: e))
            try w.Str("param\n")
            try Mixed(mut w, (a: 1, b: 2), e)
            try Mixed(mut w, (a: 1), g)
            try Mixed2(mut w, (a: 1, b: 2), (c: 3), e)
            try Mixed2(mut w, (a: 1), (c: 3, d: 4), g)
            try Mixed3(mut w, (a: 1, b: 2), (c: 3), (d: 4, f: 5), e)
            try w.Str("none\n")
            try Mixed(mut w, (), e)
            try Mixed2(mut w, (a: 1), (), g)
            try Cross(mut w, (e: e), ())
            return
        }
        _ = f
        return
    }
    _ = r
}
