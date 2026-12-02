// verdict: reject E1101
// note: a method call on a field of a packed struct below its type's alignment borrows the field, as `&` and `mut` do, so `&self` and `mut self` need unsafe; a field at its alignment, a by-value receiver, a field through a reference, a struct that is not packed and a call inside unsafe need none; pkg.mk lists the module in unsafe_modules
import std.atomic

struct Count {
    n: u64
}

Count.Get(&self): u64 {
    return self.n
}

Count.Bump(mut self) {
    self.n += 1
}

Count.Value(self): u64 {
    return self.n
}

struct Small {
    b: u8
}

Small.Get(&self): u8 {
    return self.b
}

packed struct Wire {
    tag: u8
    c: Count
    s: Small
    a: atomic.Atomic[u64]
}

packed(8) struct Wide {
    tag: u8
    c: Count
}

struct Loose {
    tag: u8
    c: Count
}

struct Holder {
    w: Wire
}

var G: Wire = Wire(tag: 1, c: Count(n: 2), s: Small(b: 3), a: atomic.Atomic[u64].New(4))

Below(w: &Wire): u64 {
    a := w.c.Get()                // <- E1101
    b := G.a.Load(atomic.Relaxed) // <- E1101
    c := (G.c).Get()              // <- E1101
    d := &w.c                     // <- E1101
    return a + b + c + d.n
}

BelowMut(var w: Wire) {
    w.c.Bump() // <- E1101
}

Fine(w: &Wire, wd: &Wide, p: &Loose, h: &Holder, c: &Count): u64 {
    a := w.s.Get()
    b := w.c.Value()
    d := wd.c.Get()
    e := p.c.Get()
    f := c.Get()
    var g: u64 = 0
    unsafe "the field is read through a borrow below its alignment on x86-64, which allows it" {
        g = w.c.Get() + h.w.c.Get()
    }
    return Cast[u64](a) + b + d + e + f + g
}
