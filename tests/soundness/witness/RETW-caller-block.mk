// verdict: reject E0505
// note: the result of Pick, a split value at one exit and `*s` at the other, is bound in Main's outer scope while short lives in an inner block; field a of the result holds the loan on short through s, so short ends while r still borrows it: E0505. If accepted, the read of r.a after the block reads a dead local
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

export Main(sys: &System): WriteError!void {
    k: i32 = 1
    kp := P(a: &k, b: &k)
    var r := Pick(&k, &kp, true)
    if k > 0 {
        short: i32 = 7
        pp := P(a: &short, b: &short)
        r = Pick(&k, &pp, false) // <- E0505
    }
    v := *r.a
    try sys.Print("{v}\n", (v))
}
