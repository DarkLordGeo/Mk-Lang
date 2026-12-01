// doc/tools.md section 3: Pager is a view of its text, so
// the result of Next stays borrowed from the whole pager (no from clause).

export struct Pager {
    export text: str
    export buf: mut []u8
    export pos: int
}

// Next returns only what self.text holds; the fix engine (deferred,
// DG142) would add `from self.text` after the result type.
export Pager.Next(mut self): ?str {
    if self.pos >= self.text.Len() {
        return none
    }
    self.pos += 1
    return some(self.text)
}

export Pager.Skip(mut self) {
    self.pos += 1
}

Use(s: &?str) {
}













Lex(pager: mut Pager) {
    a := pager.Next()
    pager.Skip()
    // a is still live here
    Use(&a)
}
