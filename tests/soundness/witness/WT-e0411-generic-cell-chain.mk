// verdict: reject E0411
// note: the instances of WT-e0411-generic-cell reached through other generic bodies: Fwd forwards its by-value T to the fallible Run, and Mid and MidLocal take the value back on Run's error edge and close it, so for T = W each changes W's cell through Run's Drain, and its caller (or Mid itself) spends the Tok a second time. Each body names its own T (SharedBeforeFail) from Run's, so the call with T = W is E0411. Mutants M-e0411-generic-call, M-e0411-generic-site and M-e0411-generic-pass accept it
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

Fwd[T: Drainer](x: T, room: bool): Full!void {
    try Run(x, room)
}

CallerFwd(room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try Fwd(w, room) // <- E0411
}

Mid[T: Drainer](x: T) {
    Run(x, false) else {
        x.Close()
    }
}

CallerMid() {
    Mid(MakeW()) // <- E0411
}

MidLocal[T: Drainer](x: T, room: bool) {
    y := x
    Run(y, room) else {
        y.Close()
    }
}

CallerMidLocal(room: bool) {
    MidLocal(MakeW(), room) // <- E0411
}
