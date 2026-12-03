// verdict: ok
// Why: a view declared outside std passed beside the reference, not held in its referent, leaves the referent's type seen through.
// What: Next returns h itself; the Link it is given and mh.b both hold y's loan, and y ends first. This package's pkg.mk lists `.` in unsafe_modules.
// How: H holds no view and reaches no H, so t.a is mh's field a: keep holds the loan on x alone.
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
    export b: &i32
}

export Next(h: &H, l: Link[i32]): &H from h {
    _ = l
    return h
}

export Main(sys: &System) {
    _ = sys
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh := H(a: &x, b: &y)
        t := Next(&mh, Link.Of[i32](&y))
        keep = t.a
    }
    Use(keep)
}