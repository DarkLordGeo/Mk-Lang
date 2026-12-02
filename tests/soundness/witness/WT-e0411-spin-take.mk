// verdict: reject E0411
// note: Drain locks its by-value Spin[?Tok] through a shared borrow, takes the Tok out, consumes it and then fails; the caller still owns the bytes it passed, Tok included, and its onerr consumes that Tok a second time (a double free for a heap resource). A Spin's shared borrow can move its value, as a Mutex's can: E0411 at the borrow, also when the Spin sits in a struct, an array or an optional, and for a Once, whose Get stores a value through a shared borrow. Mutant M-e0411-cell accepts it
import std.atomic
import std.sync

error Full

linear struct Tok {
    id: int
}

Spend(r: Tok) {
    Tok(id: _) := r
}

TakeAll(s: atomic.Spin[?Tok]) {
    match s.Into() {
        some(r) {
            Spend(r)
        }
        none {}
    }
}

DrainOne(s: &atomic.Spin[?Tok]) {
    var g := s.Lock()
    v := Replace(g.Mut(), none)
    g.Unlock()
    match v {
        some(r) {
            Spend(r)
        }
        none {}
    }
}

Drain(s: atomic.Spin[?Tok], room: bool): Full!void {
    var g := s.Lock() // <- E0411
    v := Replace(g.Mut(), none)
    g.Unlock()
    match v {
        some(r) {
            Spend(r)
        }
        none {}
    }
    if !room {
        fail Full
    }
    TakeAll(s)
}

Caller(room: bool): Full!void {
    s := atomic.Spin[?Tok].New(some(Tok(id: 1)))
    onerr TakeAll(s)
    try Drain(s, room)
}

struct Held {
    n: int
    s: atomic.Spin[?Tok]
}

InStruct(h: Held, room: bool): Full!void {
    DrainOne(&h.s) // <- E0411
    if !room {
        fail Full
    }
    Held(n: _, s) := h
    TakeAll(s)
}

InArray(a: [2]atomic.Spin[?Tok], room: bool): Full!void {
    DrainOne(&a[0]) // <- E0411
    if !room {
        fail Full
    }
    [x, y] := a
    TakeAll(x)
    TakeAll(y)
}

InOptional(o: ?atomic.Spin[?Tok], room: bool): Full!void {
    if s := &o { // <- E0411
        DrainOne(s)
    }
    if !room {
        fail Full
    }
    if s := o {
        TakeAll(s)
    }
}

MakeTok(): Tok {
    return Tok(id: 2)
}

FillOnce(o: sync.Once[Tok], io: Io, room: bool): Full|Canceled!void {
    r := try o.Get(io, MakeTok) // <- E0411
    if r.id > 1 && !room {
        fail Full
    }
    if x := o.Into() {
        Spend(x)
    }
}
