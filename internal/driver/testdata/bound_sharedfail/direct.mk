// Why: a direct method call must judge the same signature without waiting for instantiation.
// What: a closed call to a method on a type with a shared cell.
// How: the cell holds a linear token, and each consumption is counted.

import std.atomic

error Full

var Spent: atomic.AtomicInt = atomic.AtomicInt.New(0)

linear struct Tok {
    id: int
}

Spend(v: ?Tok) {
    match v {
        some(Tok(id: _)) {
            _ = Spent.Add(1)
        }
        none {}
    }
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
        Spend(v)
    }

    Close(self) {
        W(s) := self
        Spend(s.Into())
    }
}

Run[T: Drainer](x: T): Full!void {
    x.Drain()
    fail Full
}

interface Putter {
    Put[T: Drainer](&self, x: T)
}

struct P {
    n: int
}

impl Putter for P {
    Put[T: Drainer](&self, x: T) {
        Run(x) else {
            x.Close()
        }
    }
}

Go[Q: Putter](q: &Q) {
    q.Put(W(s: atomic.Spin[?Tok].New(some(Tok(id: 1)))))
}

export Main(sys: &System): WriteError!void {
    P(n: 1).Put(W(s: atomic.Spin[?Tok].New(some(Tok(id: 1))))) // <- E0411
    try sys.Print("one Tok made, spent {n} times\n", (n: Spent.Load()))
}
