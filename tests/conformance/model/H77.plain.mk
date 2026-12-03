// verdict: ok
// case: H77.plain
// note: H77's generic with a plain cell: `Put`'s signature names `T`, since its body borrows the by-value `x` shared and can fail after, but `Count`'s `Spin` holds an `i32`, a plain value, so the instance with `T = Count` is accepted: on `Full` the caller still owns `c`, and nothing in its cell can be closed twice. `Slot`, whose `Spin` holds a `?Res`, is accepted when `Check` takes it by reference, so a failure hands nothing back
import std.atomic

error Full

interface Drain {
    Drain(&self)
}

struct Count {
    s: atomic.Spin[i32]
}

impl Drain for Count {
    Drain(&self) {
        var g := self.s.Lock()
        *g.Mut() = 0
        g.Unlock()
    }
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

Check[T: Drain](x: &T, room: bool): Full!void {
    x.Drain()
    if !room {
        fail Full
    }
}

PlainCell(): Full!Count {
    c := Count(s: atomic.Spin[i32].New(1))
    return try Put(c, Cond())
}

ByReference(): Full!Slot {
    s := Slot(s: atomic.Spin[?Res].New(some(Acquire("a"))))
    onerr s.Close()
    try Check(&s, Cond())
    return s
}
