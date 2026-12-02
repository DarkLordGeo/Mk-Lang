// Why: a cell's lock word may sit inside another type, and a shared borrow of
// such a cell held by value before a failure is a change all the same.
//
// What: Tok and Spend; Lock, a struct of one raw.Atomic; LockCell, FlagCell
// and WordCell, a Lock, an atomic.AtomicBool and an atomic.Atomic[u32] beside
// a ?Tok, each with New, Take and Into.
//
// How: Take moves the Tok out through a shared borrow, which only unsafe code
// can do, so this module is listed in unsafe_modules.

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

export linear struct FlagCell {
    busy: atomic.AtomicBool
    v: ?Tok
}

export FlagCell.New(t: Tok): FlagCell {
    return FlagCell(busy: atomic.AtomicBool.New(false), v: some(t))
}

export FlagCell.Take(&self): ?Tok {
    p := raw.Of(&self.v)
    unsafe "the cell is locked by busy; v moves out and none moves in" {
        old := raw.Read(p)
        raw.Write(p, none)
        return old
    }
}

export FlagCell.Into(self): ?Tok {
    FlagCell(busy: _, v) := self
    return v
}

export linear struct WordCell {
    word: atomic.Atomic[u32]
    v: ?Tok
}

export WordCell.New(t: Tok): WordCell {
    return WordCell(word: atomic.Atomic[u32].New(0), v: some(t))
}

export WordCell.Take(&self): ?Tok {
    p := raw.Of(&self.v)
    unsafe "the cell is locked by word; v moves out and none moves in" {
        old := raw.Read(p)
        raw.Write(p, none)
        return old
    }
}

export WordCell.Into(self): ?Tok {
    WordCell(word: _, v) := self
    return v
}
