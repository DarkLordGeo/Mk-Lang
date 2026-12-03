// verdict: reject E0411
// note: Pong borrows its by-value x through Drain and then fails, so it names its T (SharedBeforeFail); Ping only forwards x to Pong, and Pong calls Ping back, so Ping's value comes from Pong's while their group is solved together, and Ping with T = W, whose Spin holds a Tok, is E0411 at CallerPing although Ping's body borrows nothing. Mutants M-e0411-generic-scc and M-e0411-generic-pass accept it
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

Ping[T: Drainer](x: T, n: int, room: bool): Full!void {
    if n == 0 {
        x.Close()
        return
    }
    try Pong(x, n - 1, room)
}

Pong[T: Drainer](x: T, n: int, room: bool): Full!void {
    x.Drain()
    if !room {
        fail Full
    }
    try Ping(x, n, room)
}

CallerPing(room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try Ping(w, 1, room) // <- E0411
}
