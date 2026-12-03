// Why: stage-7 judgement distinguishes a temporary, a field move, and a whole local.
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

interface Sink[T] {
    Put(&self, x: T, room: bool): Full!void
}

struct Bag[U] {
    n: int
}

impl Sink[W] for Bag[W] {
    Put(&self, x: W, room: bool): Full!void {
        if !room {
            fail Full
        }
        x.Close()
    }
}

struct H {
    w: W
    n: int
}

GoTemp[Q: Sink[W]](q: &Q, room: bool): Full!void {
    try q.Put(MakeW(), room)
}

GoField[Q: Sink[W]](q: &Q, room: bool): Full!void {
    h := H(w: MakeW(), n: 1)
    try q.Put(h.w, room)
}

GoConcrete[Q: Sink[W]](q: &Q, room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try q.Put(w, room)
}

export Main(sys: &System): Full!void {
    b := Bag[W](n: 1)
    GoConcrete(&b, false) else {}
    sys.Print("one Tok made, spent {n} times\n", (n: Spent.Load())) else {}
}
