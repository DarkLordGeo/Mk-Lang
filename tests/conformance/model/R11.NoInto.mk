// verdict: reject E0604
// case: R11.NoInto
// also: H36
export struct Index {
    export words: List[str]
}

export Index.Add(mut self, word: str): OutOfMemory!void {
    try self.words.Push(word) // <- E0604
}
