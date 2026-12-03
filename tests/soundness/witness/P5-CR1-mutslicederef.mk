// verdict: reject E0505
// note: the direct write's walk on, and the lowering of `mut *s` on a mut []T: Get returns `mut *s.xs`, which
// lowers as the reborrow, and the write through the result
// reaches the caller's array: E0505. Mutant M-D790-walk accepts it
// `return mut *s.xs` on a `mut []T` field checks and lowers;
// P5-CR1-x02slice uses s.xs[..] instead.
// The shape: P5-CR1-x02mutfield with a `mut []?&i32` field. Get's clause `from s`
// gives it H(s) (a mut reference at any depth, R10 row 2), so p holds the loan of
// the plain local sv; the index write p[0] = some(&n) lands on sv, not on the
// caller's array. Run reads arr[0] after Stash returned and the stack was
// clobbered: before*10^7 + after, any after other than 5 is the dead frame.
// Without the clause Get, being module-private, would infer its summary, whose
// path origin hands p the caller's loan, and the write would reach it without
// the walk.
struct S {
    xs: mut []?&i32
}

Get(s: mut S): mut []?&i32 from s {
    return mut *s.xs
}

Stash(xs: mut []?&i32): int {
    var sv := S(xs: xs)
    p := Get(mut sv)
    var n: i32 = 5
    p[0] = some(&n) // <- E0505
    return 0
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

Run(): int {
    var arr: [2]?&i32 = [none; 2]
    if Stash(mut arr[..]) != 0 {
        return -2
    }
    var before: i32 = -1
    if r := arr[0] {
        before = *r
    }
    _ = Clobber(1000000)
    var after: i32 = -1
    if r := arr[0] {
        after = *r
    }
    return Cast[int](before) * 10000000 + Cast[int](after)
}

export Main(sys: &System): WriteError!void {
    r := Run()
    try sys.Print("result {r}\n", (r))
}
