// verdict: reject E0505
// Why: a view declared outside std is opaque to the self-reach walk even when its storage is a typed reference: a &u8 may hold the address of any T, as dyn.SharedRef's does.
// What: Link[T] keeps a T's first byte as r: &u8; Next returns the H mh.nx links to, g, whose a holds the loan on y. This package's pkg.mk lists `.` in unsafe_modules.
// How: H reaches itself through ?Link[H], so t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, g's loan among it. With Link walked through its &u8 field H reached nothing, t.a was mh's field a, the loan on x, and keep read y's dead slot.
import std.raw

export plain view struct Link[T] {
    r: &u8
}

export Link.Of[T](x: &T): Link[T] from x {
    unsafe "witness: a T's first byte, as dyn.SharedRef keeps it" {
        return Link[T](r: &*raw.PtrCast[T, u8](raw.Of(x)))
    }
}

export Link[T].Get(self): &T from self {
    unsafe "witness: r is the first byte of the T this handle borrows" {
        return &*raw.PtrCast[u8, T](raw.Of(self.r))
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