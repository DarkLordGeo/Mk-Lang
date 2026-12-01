// verdict: reject E0604
// note: a store into state reached through the one state field of a `&Ctx` names the field (`field: c.st`) and says to pass it beside the `Ctx` with `*c into st` (doc/codebase.md section 3)
export struct Shared {
    export m: Mutex[TextMap[HeapText]]
}

export struct Ctx {
    export st: &Shared
    export a: &Alloc
    export io: Io
}

export Put(c: &Ctx, key: str, value: str): Canceled|OutOfMemory!void {
    var g := try c.st.m.Lock(c.io)
    defer g.Unlock()
    var v := HeapText.New(c.a)
    onerr v.Free(c.a)
    try v.Push(c.a, value)
    try g.Mut().Set(c.a, key, v) // <- E0604
}
