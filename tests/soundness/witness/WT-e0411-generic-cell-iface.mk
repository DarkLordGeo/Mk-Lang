// verdict: reject E0411
// note: Through[R] hands its by-value r to the fallible interface method Go, which takes r back on its error edge; the impl Go reaches is chosen per instance, and Twin[T]'s Go borrows its self shared through Drain and then fails, so with R = Twin[W] the call changes W's cell, fails, and CallerThrough's onerr spends the Tok a second time. Through cannot know the impl, so it names R (SharedBeforeFail), and the call with R = Twin[W] is E0411. Mutants M-e0411-generic-call and M-e0411-generic-iface accept it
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

interface Runner {
    Go(self, room: bool): Full!void
}

struct Twin[T] {
    a: T
}

impl[T: Drainer] Runner for Twin[T] {
    Go(self, room: bool): Full!void {
        self.a.Drain()
        if !room {
            fail Full
        }
        Twin(a) := self
        a.Close()
    }
}

Through[R: Runner](r: R, room: bool): Full!void {
    try r.Go(room)
}

CallerThrough(room: bool): Full!void {
    p := Twin[W](a: MakeW())
    onerr {
        Twin(a) := p
        a.Close()
    }
    try Through(p, room) // <- E0411
}
