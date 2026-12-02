// verdict: ok
// Why: a reference to the payload of a split ?H local points at all of what the local keeps field sets for, so a field read through it reads that field alone.
// What: h.a in a some(h) arm of a match on &mh (Body), A(h) there (CallSite), and ReadA's h.a through its &?H parameter (Param) hold the loan on x alone, so y may end first.
// How: ?H holds its one H inline, at its payload, so the loaned place's type and the referent are compared through any ?T. Compared as they are (?H is not H), all three are refused with E0505.
struct H {
    a: &i32
    b: &i32
}

A(o: &H): &i32 {
    return o.a
}

ReadA(q: &?H, d: &i32): &i32 {
    return match q {
        some(h) { h.a }
        none { d }
    }
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh: ?H = some(H(a: &x, b: &y))
        rm := &mh
        match rm {
            some(h) { keep = h.a }
            none {}
        }
    }
    Use(keep)
}

CallSite() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh: ?H = some(H(a: &x, b: &y))
        rm := &mh
        match rm {
            some(h) { keep = A(h) }
            none {}
        }
    }
    Use(keep)
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh: ?H = some(H(a: &x, b: &y))
        keep = ReadA(&mh, &x)
    }
    Use(keep)
}
