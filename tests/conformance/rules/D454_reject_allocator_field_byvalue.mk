// verdict: reject E0604
// rule: D-454
// note: a by-value parameter whose allocator sits beside the mut &i32 field, in each form here: a nested struct, ?&Arena (also read through if), [2]&Alloc, an enum payload, a view struct, a List, a Box[Arena]. The clause the diagnostic names, s: D into s, clears each (D454_accept_allocator_field_shapes_declared)
Put(src: mut &i32, dst: mut mut &i32) *src into dst {
    **dst = *src
}

export struct In {
    export a: &Arena
}

export struct D1 {
    export a: &i32
    export b: mut &i32
    export inn: In
}

export F1(var s: D1) {
    Put(mut s.a, mut s.b) // <- E0604
}

export struct D2 {
    export a: &i32
    export b: mut &i32
    export oa: ?&Arena
}

export F2(var s: D2) {
    Put(mut s.a, mut s.b) // <- E0604
}

export G2(var s: D2) {
    if a := s.oa {
        _ = a
        Put(mut s.a, mut s.b) // <- E0604
    }
}

export struct D3 {
    export a: &i32
    export b: mut &i32
    export as: [2]&Alloc
}

export F3(var s: D3) {
    x := s.as[0]
    _ = x
    Put(mut s.a, mut s.b) // <- E0604
}

export enum E4 {
    A(ar: &Arena)
    B(n: i32)
}

export struct D4 {
    export a: &i32
    export b: mut &i32
    export e: E4
}

export F4(var s: D4) {
    Put(mut s.a, mut s.b) // <- E0604
}

export view struct D5 {
    a: &i32
    b: mut &i32
    ar: &Arena
}

export F5(var s: D5) {
    Put(mut s.a, mut s.b) // <- E0604
}

export struct D7 {
    export a: &i32
    export b: mut &i32
    export l: List[i32]
}

export F7(var s: D7) {
    Put(mut s.a, mut s.b) // <- E0604
}

export linear mut view struct D8 {
    export a: &i32
    export b: mut &i32
    export bx: Box[Arena]
}

export F8(var s: D8, h: &Heap) {
    Put(mut s.a, mut s.b) // <- E0604
    D8(a: _, b: _, bx: bx) := s
    ar := bx.Take(h.Alloc())
    ar.Free()
}

export Main(sys: &System): void {
}
