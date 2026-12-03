// verdict: reject E0505
// Why: a view declared outside std is opaque to the self-reach walk, behind a parameter as at a local.
// What: ReadDeep reads t.a of t := Next(q); Next returns the H that q's referent links to through a Link[H] keeping its address as a uint, g, whose a holds the loan on y. This package's pkg.mk lists `.` in unsafe_modules.
// How: H reaches itself through ?Link[H], so Next(q) holds q's inner loan beside its loan of the referent, and ReadDeep's result reads mh whole at the call: keep holds g's loan. With Link walked through its uint field ReadDeep's result was mh's field a, the loan on x, and keep read y's dead slot.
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
ReadDeep(q: &H): &i32 {
    t := Next(q)
    return t.a
}

export Main(sys: &System) {
    _ = sys
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(Link.Of[H](&g)))
        keep = ReadDeep(&mh) // <- E0505
    }
    Use(keep)
}