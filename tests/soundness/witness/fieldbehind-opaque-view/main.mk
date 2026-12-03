// verdict: reject E0505
// Why: a view declared outside std is opaque to the self-reach walk: what it keeps is what its unsafe code makes of it, whatever its fields say.
// What: Link[T] keeps the address of a T as a uint, its Of holding x's loan and its Get handing back a reference under that loan; Next returns the H mh.nx links to, g, whose a holds the loan on y. This package's pkg.mk lists `.` in unsafe_modules.
// How: H reaches itself through ?Link[H], so t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, g's loan among it. With Link walked through its uint field H reached nothing, t.a was mh's field a, the loan on x, and keep read y's dead slot.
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
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(Link.Of[H](&g)))
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}