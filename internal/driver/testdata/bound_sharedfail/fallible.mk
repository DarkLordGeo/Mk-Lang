// Why: the rule applies even when no cell is passed by value to a fallible method.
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

interface Taker2 {
    Take(&self, room: bool): Full!void
}

struct K2[U] {
    s: atomic.Spin[?U]
}

impl[U: Drainer] Taker2 for K2[U] {
    Take(&self, room: bool): Full!void {
        var g := self.s.Lock()
        v := Replace(g.Mut(), none)
        g.Unlock()
        match v {
            some(u) {
                Run(u, false) else {
                    u.Close()
                }
            }
            none {}
        }
        if !room {
            fail Full
        }
    }
}

Go[Q: Taker2](q: &Q, room: bool): Full!void {
    try q.Take(room) // <- E0411
}

export Main(sys: &System): Full!void {
    k := K2[W](s: atomic.Spin[?W].New(some(MakeW())))
    Go(&k, true) else {}
    K2(s) := k
    match s.Into() {
        some(w) {
            w.Close()
        }
        none {}
    }
    sys.Print("one Tok made, spent {n} times\n", (n: Spent.Load())) else {}
}
