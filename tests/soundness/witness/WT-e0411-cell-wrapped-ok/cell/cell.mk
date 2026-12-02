// A cell of a linear Tok whose lock word is a struct of one raw.Atomic, and
// a counter: an AtomicInt beside a plain count.
import std.atomic
import std.raw

export linear struct Tok {
    export id: int
}

export Spend(t: Tok) {
    Tok(id: _) := t
}

struct Lock {
    a: raw.Atomic[u32]
}

export linear struct LockCell {
    word: Lock
    v: ?Tok
}

export LockCell.New(t: Tok): LockCell {
    return LockCell(word: Lock(a: raw.Atomic[u32].New(0)), v: some(t))
}

export LockCell.Take(&self): ?Tok {
    p := raw.Of(&self.v)
    unsafe "the cell is locked by word; v moves out and none moves in" {
        old := raw.Read(p)
        raw.Write(p, none)
        return old
    }
}

export LockCell.Into(self): ?Tok {
    LockCell(word: _, v) := self
    return v
}

export struct Counter {
    export hits: atomic.AtomicInt
    export n: int
}

export Counter.New(n: int): Counter {
    return Counter(hits: atomic.AtomicInt.New(0), n: n)
}

export Counter.Hit(&self): i64 {
    return self.hits.Add(1)
}
