// verdict: ok
// note: the field rows keep their precision: Pick's split exit puts y in field b only and its whole exit `*s` holds what s's referent holds, here k alone; so short, which only field b holds, may end while r.a is still read
struct P {
    a: &i32
    b: &i32
}

Pick(x: &i32, y: &i32, s: &P, c: bool): P {
    if c {
        return P(a: x, b: y)
    }
    return *s
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    kp := P(a: &k, b: &k)
    var r := Pick(&k, &k, &kp, false)
    if k > 0 {
        short: i32 = 7
        r = Pick(&k, &short, &kp, true)
        w := *r.b
        try sys.Print("{w}\n", (w))
    }
    v := *r.a
    try sys.Print("{v}\n", (v))
}
