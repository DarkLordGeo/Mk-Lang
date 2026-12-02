// Why: the witness needs a cell whose lock word is written in its own
// declaration beside a linear value, and an atomic word beside a plain count,
// which is no such cell.
//
// What: Tok and Spend; TokCell, a raw.Atomic beside a ?Tok, with New, Take
// and Into; Word, a raw.Atomic beside a plain count, with New and Bump.
//
// How: Take moves the Tok out through a shared borrow, which only unsafe code
// can do, so this module is listed in unsafe_modules.

import std.raw

export linear struct Tok {
    export id: int
}

export Spend(t: Tok) {
    Tok(id: _) := t
}

export linear struct TokCell {
    word: raw.Atomic[u32]
    v: ?Tok
}

export TokCell.New(t: Tok): TokCell {
    return TokCell(word: raw.Atomic[u32].New(0), v: some(t))
}

export TokCell.Take(&self): ?Tok {
    p := raw.Of(&self.v)
    unsafe "the cell is locked by word; v moves out and none moves in" {
        old := raw.Read(p)
        raw.Write(p, none)
        return old
    }
}

export TokCell.Into(self): ?Tok {
    TokCell(word: _, v) := self
    return v
}

export struct Word {
    word: raw.Atomic[u32]
    n: int
}

export Word.New(n: int): Word {
    return Word(word: raw.Atomic[u32].New(0), n: n)
}

export Word.Bump(&self): u32 {
    return self.word.Add(1)
}
