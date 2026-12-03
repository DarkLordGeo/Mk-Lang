// verdict: reject E0505
// Why: a referent that holds a view declared outside std and a fn-typed field is opaque to the self-reach walk through either.
// What: Link[T] keeps the address of a T as a uint; H also holds f: ?fn(i32): i32. Next returns the H mh.nx links to, g, whose a holds the loan on y. This package's pkg.mk lists `.` in unsafe_modules.
// How: H reaches itself, so t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, g's loan among it, so keep cannot outlive y.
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
    export f: ?fn(i32): i32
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
        g := H(a: &y, nx: none, f: none)
        mh := H(a: &x, nx: some(Link.Of[H](&g)), f: none)
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}