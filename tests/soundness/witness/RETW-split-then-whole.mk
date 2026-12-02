// verdict: reject E0603
// note: Pick returns a split value at one exit and a whole value (`*s`) at the other; its inferred result rows for fields a and b must cover the whole exit's loans behind s too. Leak passes &pp, whose fields borrow its own local, and returns the result: E0603. If accepted, Main reads a dead frame through r.a
struct P {
    a: &i32
    b: &i32
}

Pick(x: &i32, s: &P, c: bool): P {
    if c {
        return P(a: x, b: x)
    }
    return *s
}

Leak(k: &i32): P from k {
    short: i32 = 7
    pp := P(a: &short, b: &short)
    return Pick(k, &pp, false) // <- E0603
}

Clobber(v: i32): i32 {
    var buf: [256]i32 = [v; 256]
    var s: i32 = 0
    for i in 0..256 {
        buf[i] = buf[i] +% Trunc[i32](i)
        s = s +% buf[i]
    }
    return s
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    r := Leak(&k)
    before := *r.a
    _ = Clobber(1000000)
    after := *r.a
    try sys.Print("before {before} after {after}\n", (before, after))
}
