// verdict: reject E0411
// Judge: build
// Why: a bound call must judge the selected impl type parameter even when the method cannot fail.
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

interface Taker[T] {
    Take(&self, x: T)
}

struct K[U] {
    n: int
}

impl[U: Drainer] Taker[U] for K[U] {
    Take(&self, x: U) {
        Run(x, false) else {
            x.Close()
        }
    }
}

Go[Q: Taker[W]](q: &Q) {
    q.Take(MakeW()) // <- E0411
}

export Main(sys: &System): Full!void {
    k := K[W](n: 1)
    Go(&k)
    sys.Print("one Tok made, spent {n} times\n", (n: Spent.Load())) else {}
}
