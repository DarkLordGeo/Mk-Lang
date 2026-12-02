// verdict: reject E0605
// note: b may borrow the global GB or the local lb, and GetM returns b.m, a path origin B(1, [0]). The loan on GB is kept behind it (a global that takes stores), so the store through the guard reaches global memory: E0605. Narrowing lb's field alone dropped it, and a local was stored into GB's Mutex
struct Box {
    m: &Mutex[?&i32]
}

MakeBox(a: &Arena): Box from a {
    m := a.Put(Mutex[?&i32].New(none)) else {
        return MakeBox(a)
    }
    return Box(m: &*m)
}

var GB: Box = MakeBox(EvalArena())

GetM(b: &Box): &Mutex[?&i32] {
    return b.m
}

Stash(io: Io): int {
    var n: i32 = 5
    lm := Mutex[?&i32].New(none)
    lb := Box(m: &lm)
    var b := &GB
    if Cond() {
        b = &lb
    }
    m := GetM(b)
    var g := m.Lock(io) else {
        return -2
    }
    g.Store(some(&n)) // <- E0605
    g.Unlock()
    return 0
}
