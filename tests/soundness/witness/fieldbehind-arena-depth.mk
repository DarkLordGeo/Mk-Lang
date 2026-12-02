// verdict: reject E0503
// note: h.w.r points into ar's memory (MkW returns `from a`), and ReadR's origin B(1, [0, 0]) is h.w.r: the result keeps the loan on ar. Stepping behind that loan read ar's own fields, what the arena holds by its making (sys.heap), so ar.Free() was accepted while r still pointed into the arena
struct W {
    r: &i32
}

struct H {
    w: W
}

MkW(a: &Arena): W from a {
    p := a.Put(i32(5)) else {
        return MkW(a)
    }
    return W(r: &*p)
}

ReadR(h: &H): &i32 {
    return h.w.r
}

export Main(sys: &System): OutOfMemory!void {
    var ar := try Arena.New(sys.heap)
    h := H(w: MkW(&ar))
    r := ReadR(&h)
    ar.Free() // <- E0503
    Use(r)
}
