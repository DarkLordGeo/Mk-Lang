// verdict: reject E0411
// note: Go hands its by-value w to Putter's Put, whose own T is W at this call: the impl the call reaches is chosen per instance, and P's Put borrows its x shared through Drain and then fails, so the call changes W's cell, fails, and Go's onerr spends the Tok a second time. The declared parameter holds the method's own T and the call's type argument for it holds a cell of a value that is not plain, so the call is E0411, whatever impl it reaches. Mutants M-e0411-generic-call and M-e0411-generic-iface-own accept it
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

interface Putter {
    Put[T: Drainer](&self, x: T, room: bool): Full!void
}

struct P {
    n: int
}

impl Putter for P {
    Put[T: Drainer](&self, x: T, room: bool): Full!void {
        x.Drain()
        if !room {
            fail Full
        }
        x.Close()
    }
}

Go[Q: Putter](q: &Q, room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try q.Put(w, room) // <- E0411
}

CallerGo(room: bool): Full!void {
    p := P(n: 1)
    try Go(&p, room)
}
