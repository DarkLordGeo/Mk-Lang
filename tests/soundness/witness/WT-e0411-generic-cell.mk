// verdict: reject E0411
// note: Run[T] borrows its by-value x through Drain, which takes the Tok out of W's Spin and spends it, and then fails; the caller still owns the bytes it passed, Tok included, and its onerr spends that Tok a second time. Run's body cannot see the cell behind T, so its signature names T (SharedBeforeFail), and the instance whose argument for T holds a cell of a value that is not plain is E0411: called directly, with the cell inside a struct or an optional of T, as a fn value, and as the by-value self of a method of a generic struct (Hold[T].Run) or of a generic impl (Twin[T]'s Go), where T is the owner's (WT-e0411-generic-cell-chain, -scc and -iface reach Run through other generic bodies). Mutants M-e0411-generic-call and M-e0411-generic-site accept it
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

Run[T: Drainer](x: T, room: bool): Full!void {
    x.Drain()
    if !room {
        fail Full
    }
    x.Close()
}

Caller(room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try Run(w, room) // <- E0411
}

struct Pair[T] {
    a: T
    n: int
}

RunPair[T: Drainer](p: Pair[T], room: bool): Full!void {
    p.a.Drain()
    if !room {
        fail Full
    }
    Pair(a, n: _) := p
    a.Close()
}

CallerPair(room: bool): Full!void {
    p := Pair[W](a: MakeW(), n: 1)
    onerr {
        Pair(a, n: _) := p
        a.Close()
    }
    try RunPair(p, room) // <- E0411
}

RunOpt[T: Drainer](o: ?T, room: bool): Full!void {
    if x := &o {
        x.Drain()
    }
    if !room {
        fail Full
    }
    if x := o {
        x.Close()
    }
}

CallerOpt(room: bool): Full!void {
    o: ?W = some(MakeW())
    onerr {
        if x := o {
            x.Close()
        }
    }
    try RunOpt(o, room) // <- E0411
}

CallerValue(room: bool): Full!void {
    f := Run[W] // <- E0411
    w := MakeW()
    onerr w.Close()
    try f(w, room)
}

struct Hold[T: Drainer] {
    a: T
}

Hold[T].Run(self, room: bool): Full!void {
    self.a.Drain()
    if !room {
        fail Full
    }
    Hold(a) := self
    a.Close()
}

CallerHold(room: bool): Full!void {
    h := Hold[W](a: MakeW())
    onerr {
        Hold(a) := h
        a.Close()
    }
    try h.Run(room) // <- E0411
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

CallerTwin(room: bool): Full!void {
    p := Twin[W](a: MakeW())
    onerr {
        Twin(a) := p
        a.Close()
    }
    try p.Go(room) // <- E0411
}
