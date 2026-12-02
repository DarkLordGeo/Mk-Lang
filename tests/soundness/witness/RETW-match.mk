// verdict: reject E0505
// note: the exits of Pick are the arms of a match: two build the result field by field, one returns `*s` whole; field b's row must cover the whole arm
struct P {
    a: &i32
    b: &i32
}

Pick(x: &i32, s: &P, n: int): P {
    match n {
        0 {
            return P(a: x, b: x)
        }
        1 {
            return *s
        }
        _ {
            return P(a: x, b: x)
        }
    }
}

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    kp := P(a: &k, b: &k)
    var r := Pick(&k, &kp, 0)
    if k > 0 {
        short: i32 = 7
        pp := P(a: &short, b: &short)
        r = Pick(&k, &pp, 1) // <- E0505
    }
    v := *r.b
    try sys.Print("{v}\n", (v))
}
