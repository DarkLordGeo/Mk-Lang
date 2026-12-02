// verdict: ok
// note: a reference to the payload of a split ?H local points at the whole of what its loan's place keeps field sets for: ?H holds one H inline, at its payload. So h.a in the body, A(h) at a call site and ReadA's h.a through its &?H parameter read field a alone, the loan on x, and y may end first. Rejected if the place's type must equal the referent's exactly (?H is not H)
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
