// verdict: reject E0502
// Why: the self-reach walk feeds the conflict checks too: a view declared outside std is opaque to it.
// What: keep := Next(&mh).a is g.a, a shared reference to y, since Next returns the H that mh.nx links to through a Link[H] keeping its address as a uint; y is written while keep lives. This package's pkg.mk lists `.` in unsafe_modules.
// How: H reaches itself through ?Link[H], so keep reads what lies behind mh, g's loan and through it y's: the write to y conflicts. With Link walked through its uint field keep held mh's field a, the loan on x alone, and the write went through under a live shared reference.
import std.raw

export plain view struct Link[T] {
    addr: uint
}

export Link.Of[T](x: &T): Link[T] from x {
    return Link[T](addr: raw.Addr(raw.Of(x)))
}

export Link[T].Get(self): &T from self {
    unsafe "witness: addr is the address of the T this handle borrows" {
        return &*raw.FromAddr[T](self.addr)
    }
}

export struct H {
    export a: &i32
    export nx: ?Link[H]
}

export Next(h: &H): &H {
    return match h.nx {
        some(l) { l.Get() }
        none { h }
    }
}
export Main(sys: &System) {
    _ = sys
    x: i32 = 1
    var y: i32 = 2
    g := H(a: &y, nx: none)
    mh := H(a: &x, nx: some(Link.Of[H](&g)))
    keep := Next(&mh).a
    y = 3 // <- E0502
    Use(keep)
}