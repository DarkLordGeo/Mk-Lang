// verdict: reject E0411
// rule: R2
// note: the memory model's H77 example: `Put` is checked once for every `T` and changes nothing it can see, but its body borrows the by-value `x` shared and can fail after, so its signature names `T`. `Slot`'s `Drain` empties the `Spin` and closes the `Res`, so the instance with `T = Slot`, whose `Spin` holds a `?Res`, is E0411 at the call: on `Full` the caller still owns the `Slot` and its `onerr` would close the same `Res` again
import std.atomic

error Full

interface Drain {
    Drain(&self)
}

struct Slot {
    s: atomic.Spin[?Res]
}

impl Drain for Slot {
    Drain(&self) {
        var g := self.s.Lock()
        v := Replace(g.Mut(), none)
        g.Unlock()
        if r := v {
            r.Close()
        }
    }
}

Slot.Close(self) {
    Slot(s) := self
    if r := s.Into() {
        r.Close()
    }
}

Put[T: Drain](x: T, room: bool): Full!T {
    x.Drain()
    if !room {
        fail Full
    }
    return x
}

Caller(): Full!Slot {
    s := Slot(s: atomic.Spin[?Res].New(some(Acquire("a"))))
    onerr s.Close()
    return try Put(s, Cond()) // <- E0411
}
