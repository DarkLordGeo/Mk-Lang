// verdict: reject E0411
// note: Go hands its by-value w to Put through Sink[W], and GoWrap hands a Wrap[W] to PutWrap: the impl each call reaches is chosen per instance, and Bag[U]'s methods borrow their x (or its field) shared through Drain and then fail, so with Q = Bag[W] the call changes W's cell, fails, and the caller's onerr spends the Tok a second time. The argument holds W where the declared parameter holds the interface's T, so each call is judged as an instance with T = W and is E0411, whatever impl it reaches. Mutants M-e0411-generic-call and M-e0411-generic-iface-param accept it
import std.atomic

error Full

linear struct Tok {
    id: int
}

Spend(r: Tok) {
    Tok(id: _) := r
}

interface Drainer {
    Drain(&self)
    Close(self)
}

struct W {
    s: atomic.Spin[?Tok]
}

impl Drainer for W {
    Drain(&self) {
        var g := self.s.Lock()
        v := Replace(g.Mut(), none)
        g.Unlock()
        match v {
            some(r) {
                Spend(r)
            }
            none {}
        }
    }

    Close(self) {
        W(s) := self
        match s.Into() {
            some(r) {
                Spend(r)
            }
            none {}
        }
    }
}

MakeW(): W {
    return W(s: atomic.Spin[?Tok].New(some(Tok(id: 1))))
}

struct Wrap[T] {
    v: T
}

interface Sink[T] {
    Put(&self, x: T, room: bool): Full!void
    PutWrap(&self, x: Wrap[T], room: bool): Full!void
}

struct Bag[U] {
    n: int
}

impl[U: Drainer] Sink[U] for Bag[U] {
    Put(&self, x: U, room: bool): Full!void {
        x.Drain()
        if !room {
            fail Full
        }
        x.Close()
    }

    PutWrap(&self, x: Wrap[U], room: bool): Full!void {
        x.v.Drain()
        if !room {
            fail Full
        }
        Wrap(v) := x
        v.Close()
    }
}

Go[Q: Sink[W]](q: &Q, room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try q.Put(w, room) // <- E0411
}

GoWrap[Q: Sink[W]](q: &Q, room: bool): Full!void {
    p := Wrap[W](v: MakeW())
    onerr {
        Wrap(v) := p
        v.Close()
    }
    try q.PutWrap(p, room) // <- E0411
}

CallerGo(room: bool): Full!void {
    b := Bag[W](n: 1)
    try Go(&b, room)
    try GoWrap(&b, room)
}
