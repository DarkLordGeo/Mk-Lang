// verdict: ok
// note: the precision twins of WT-e0411-generic-cell: a Spin of a plain value passed by value into a fallible generic, a cell passed into a generic that cannot fail (it consumes the argument on every path), a cell passed by reference, a fallible generic that forwards its own by-value T (its callers are judged at their calls), the plain-cell instance as a fn value, through a generic body that takes the value back on the error edge, through a recursive pair, as the self of a generic struct's or impl's method and through a fallible interface call, a generic body that hands a Plain T to a fallible generic and takes it back on the error edge, the plain-cell calls of WT-e0411-generic-cell-iface-param and -own (an interface's T, a Wrap of it and a method's own T, each a Spin of a plain value), a cell passed by reference to a method's own T, and a cell passed by value to an interface method that declares the cell's own type, which its impls judge in their bodies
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

Run[T: Drainer](x: T, room: bool): Full!void {
    x.Drain()
    if !room {
        fail Full
    }
    x.Close()
}

PlainCell(room: bool): Full!void {
    n := N(s: atomic.Spin[i32].New(1))
    onerr n.Close()
    try Run(n, room)
}

Consume[T: Drainer](x: T) {
    x.Drain()
    x.Close()
}

NoFail() {
    Consume(MakeW())
}

RunRef[T: Drainer](x: &T, room: bool): Full!void {
    x.Drain()
    if !room {
        fail Full
    }
}

ByRef(room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try RunRef(&w, room)
    w.Close()
}

Fwd[T: Drainer](x: T, room: bool): Full!void {
    try Run(x, room)
}

FwdPlain(room: bool): Full!void {
    n := N(s: atomic.Spin[i32].New(1))
    onerr n.Close()
    try Fwd(n, room)
}

ValuePlain(room: bool): Full!void {
    f := Run[N]
    n := N(s: atomic.Spin[i32].New(1))
    onerr n.Close()
    try f(n, room)
}

Mid[T: Drainer](x: T) {
    Run(x, false) else {
        x.Close()
    }
}

MidPlain() {
    Mid(N(s: atomic.Spin[i32].New(1)))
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

PingPlain(room: bool): Full!void {
    n := N(s: atomic.Spin[i32].New(1))
    onerr n.Close()
    try Ping(n, 1, room)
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

HoldPlain(room: bool): Full!void {
    h := Hold[N](a: N(s: atomic.Spin[i32].New(1)))
    onerr {
        Hold(a) := h
        a.Close()
    }
    try h.Run(room)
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

TwinPlain(room: bool): Full!void {
    p := Twin[N](a: N(s: atomic.Spin[i32].New(1)))
    onerr {
        Twin(a) := p
        a.Close()
    }
    try p.Go(room)
}

Through[R: Runner](r: R, room: bool): Full!void {
    try r.Go(room)
}

ThroughPlain(room: bool): Full!void {
    p := Twin[N](a: N(s: atomic.Spin[i32].New(1)))
    onerr {
        Twin(a) := p
        a.Close()
    }
    try Through(p, room)
}

Keep[T](x: T, room: bool): Full!T {
    if !room {
        fail Full
    }
    return x
}

Again[T: Plain](x: T): T {
    return Keep(x, false) else {
        return x
    }
}

struct Wrap[T] {
    v: T
}

interface Sink[T] {
    Put(&self, x: T, room: bool): Full!void
    PutWrap(&self, x: Wrap[T], room: bool): Full!void
}

struct Bag[U] {
    n: int
}

impl[U: Drainer] Sink[U] for Bag[U] {
    Put(&self, x: U, room: bool): Full!void {
        x.Drain()
        if !room {
            fail Full
        }
        x.Close()
    }

    PutWrap(&self, x: Wrap[U], room: bool): Full!void {
        x.v.Drain()
        if !room {
            fail Full
        }
        Wrap(v) := x
        v.Close()
    }
}

SinkPlain[Q: Sink[N]](q: &Q, room: bool): Full!void {
    n := N(s: atomic.Spin[i32].New(1))
    onerr n.Close()
    try q.Put(n, room)
}

SinkWrapPlain[Q: Sink[N]](q: &Q, room: bool): Full!void {
    p := Wrap[N](v: N(s: atomic.Spin[i32].New(1)))
    onerr {
        Wrap(v) := p
        v.Close()
    }
    try q.PutWrap(p, room)
}

interface Putter {
    Put[T: Drainer](&self, x: T, room: bool): Full!void
    Peek[T: Drainer](&self, x: &T, room: bool): Full!void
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

    Peek[T: Drainer](&self, x: &T, room: bool): Full!void {
        x.Drain()
        if !room {
            fail Full
        }
    }
}

PutterPlain[Q: Putter](q: &Q, room: bool): Full!void {
    n := N(s: atomic.Spin[i32].New(1))
    onerr n.Close()
    try q.Put(n, room)
}

PeekCell[Q: Putter](q: &Q, room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try q.Peek(&w, room)
    w.Close()
}

interface Keeper {
    Take(&self, x: W, room: bool): Full!void
}

impl Keeper for P {
    Take(&self, x: W, room: bool): Full!void {
        if !room {
            fail Full
        }
        x.Close()
    }
}

KeepCell[Q: Keeper](q: &Q, room: bool): Full!void {
    w := MakeW()
    onerr w.Close()
    try q.Take(w, room)
}
