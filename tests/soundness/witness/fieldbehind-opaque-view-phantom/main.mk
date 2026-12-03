// verdict: reject E0505
// Why: a view declared outside std need not name what it keeps in its type arguments, so walking them would not do: the view is opaque.
// What: Any[Tag] keeps the address of any T as a uint, Of[T] and Get[T] naming T per call; H holds ?Any[i32] yet links to an H, and Next returns g, whose a holds the loan on y. This package's pkg.mk lists `.` in unsafe_modules.
// How: H reaches itself through ?Any[i32], so t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, g's loan among it. Walked through its fields or its type argument, Any[i32] reached only an i32, t.a was mh's field a, the loan on x, and keep read y's dead slot.
import std.raw

export plain view struct Any[Tag] {
    addr: uint
}

export Any[Tag].Of[T](x: &T): Any[Tag] from x {
    return Any[Tag](addr: raw.Addr(raw.Of(x)))
}

export Any[Tag].Get[T](self): &T from self {
    unsafe "witness: addr is the address of the T this handle borrows" {
        return &*raw.FromAddr[T](self.addr)
    }
}

export struct H {
    export a: &i32
    export nx: ?Any[i32]
}

export Next(h: &H): &H {
    return match h.nx {
        some(l) { l.Get[H]() }
        none { h }
    }
}

export Main(sys: &System) {
    _ = sys
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(Any[i32].Of[H](&g)))
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}