// verdict: ok
// note: the precision twins of WT-e0411-spin-take: a Spin of a plain value, a Spin behind a reference parameter, a by-value Spin borrowed only after the last failure point, and a Box, whose value lives behind a pointer that the caller's copy shares, may all be borrowed before a failure
import std.atomic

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

PlainSpin(s: atomic.Spin[i32], room: bool): Full!i32 {
    var g := s.Lock()
    n := *g.Ref()
    g.Unlock()
    if !room {
        fail Full
    }
    return n
}

ByRef(s: &atomic.Spin[?Tok], room: bool): Full!void {
    DrainOne(s)
    if !room {
        fail Full
    }
}

AfterFailure(s: atomic.Spin[?Tok], room: bool): Full!void {
    if !room {
        fail Full
    }
    DrainOne(&s)
    TakeAll(s)
}

Peek(b: &Box[Tok]): int {
    return b.Ref().id
}

Boxed(b: Box[Tok], a: &Alloc, room: bool): Full!int {
    n := Peek(&b)
    if !room {
        fail Full
    }
    Spend(b.Take(a))
    return n
}
