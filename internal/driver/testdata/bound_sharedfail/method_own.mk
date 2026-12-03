// Why: a method can borrow before an error return inside a non-fallible impl.
// What: a closed call to a method on a type with a shared cell.
// How: the cell holds a linear token, and each consumption is counted.

import std.atomic

error Full

var Spent: atomic.AtomicInt = atomic.AtomicInt.New(0)

linear struct Tok {
    id: int
}

Spend(r: Tok) {
    Tok(id: _) := r
    _ = Spent.Add(1)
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

struct N {
    s: atomic.Spin[i32]
}

impl Drainer for N {
    Drain(&self) {
        var g := self.s.Lock()
        *g.Mut() = 0
        g.Unlock()
    }

    Close(self) {
        N(s: _) := self
    }
}

MakeW(): W {
    return W(s: atomic.Spin[?Tok].New(some(Tok(id: 1))))
}

MakeN(): N {
    return N(s: atomic.Spin[i32].New(1))
}

Run[T: Drainer](x: T, room: bool): Full!void {
    x.Drain()
    if !room {
        fail Full
    }
    x.Close()
}

interface Putter {
    Put[T: Drainer](&self, x: T)
}

struct P {
    n: int
}

impl Putter for P {
    Put[T: Drainer](&self, x: T) {
        Run(x, false) else {
            x.Close()
        }
    }
}

Go[Q: Putter](q: &Q) {
    q.Put(MakeW()) // <- E0411
}

export Main(sys: &System): Full!void {
    p := P(n: 1)
    Go(&p)
    sys.Print("one Tok made, spent {n} times\n", (n: Spent.Load())) else {}
}
