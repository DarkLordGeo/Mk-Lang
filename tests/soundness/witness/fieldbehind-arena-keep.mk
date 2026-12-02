// verdict: reject E0503
// note: ReadR's argument p points into ar's memory (ar.Put), so its loan targets the arena itself, and h.w.r points into the arena too (q). ReadR's origin B(1, [0, 0]) read behind that loan keeps it, as every value read out of an arena does, so ar.Free() under r is E0503. Read as what the arena holds by its making (sys.heap) without the keep, r held no loan of ar and Use(r) read freed arena memory
struct W {
    r: &i32
}

struct H {
    w: W
}

ReadR(h: &H): &i32 {
    return h.w.r
}

export Main(sys: &System): OutOfMemory!void {
    var ar := try Arena.New(sys.heap)
    q := ar.Put(i32(5)) else {
        ar.Free()
        return
    }
    p := ar.Put(H(w: W(r: &*q))) else {
        ar.Free()
        return
    }
    r := ReadR(&*p)
    ar.Free() // <- E0503
    Use(r)
}
