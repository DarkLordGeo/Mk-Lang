// Why: map entries, the hashed lookups and the heap list's SwapRemove and
// Truncate must behave alike on every target and profile.
//
// What: Main prints what Entry, Has, KeyHash and GetHashed give on
// HeapMap, Map and TextMap, and what SwapRemove and Truncate leave.
//
// How: counts keys through entries, checks a present and an absent key,
// runs one seeded history through Set and through Entry and compares the
// maps' iteration order, and edits a list of eight ints.

// Count adds 1 to k's count through one entry: Insert when k is absent,
// Value when it is present.
Count[K: Hash + Eq + Plain](a: &Alloc, m: mut HeapMap[K, int], k: K): OutOfMemory!void {
    var e := m.Entry(&k)
    if v := e.Value() {
        *v += 1
        return
    }
    _ = try e.Insert(a, k, 1)
}

// History runs a seeded run of n inserts and removes on m, over the keys
// 0 to 96, through Set or through an entry.
History(a: &Alloc, m: mut HeapMap[int, int], entry: bool, n: int): OutOfMemory!void {
    var s: u64 = 12345
    for op in 0..n {
        s = s *% 6364136223846793005 +% 1442695040888963407
        k := Cast[int]((s >> 40) % 97)
        if (s >> 20) % 3 == 0 {
            _ = m.Remove(&k)
        } else if entry {
            var e := m.Entry(&k)
            if v := e.Value() {
                *v = op
            } else {
                _ = try e.Insert(a, k, op)
            }
        } else {
            try m.Set(a, k, op)
        }
    }
}

// Order is the map's entries in iteration order, as one number.
Order(m: &HeapMap[int, int]): u64 {
    var d: u64 = 14695981039346656037
    var it := m.Iter()
    for {
        e := it.Next() else {
            break
        }
        d = (d ^ Cast[u64](*e.key)) *% 1099511628211
        d = (d ^ Cast[u64](*e.value)) *% 1099511628211
    }
    return d
}

Maps(h: &Alloc, w: mut Writer): OutOfMemory|WriteError!void {
    var m := HeapMap[int, int].New(h)
    defer m.Free(h)
    for i in 0..30 {
        try Count(h, mut m, i % 7)
    }
    k0 := 0
    k3 := 3
    c0 := *m.Get(&k0).Must()
    c3 := *m.Get(&k3).Must()
    has := m.Has(&k3)
    k9 := 9
    var e := m.Entry(&k9)
    f := e.Found()
    v := try e.Insert(h, k9, 90)
    *v += 1
    g := *m.GetHashed(m.KeyHash(&k9), &k9).Must()
    try Print(w, "counts {c0} {c3} {has} {f} {g}\n", (c0, c3, has, f, g))
    var setm := HeapMap[int, int].New(h)
    defer setm.Free(h)
    var entm := HeapMap[int, int].New(h)
    defer entm.Free(h)
    try History(h, mut setm, false, 3000)
    try History(h, mut entm, true, 3000)
    same := Order(&setm) == Order(&entm)
    n := entm.Len()
    try Print(w, "history {same} {n}\n", (same, n))
    var tm := TextMap[int].New(h)
    defer tm.Free(h)
    for key in ["", "short", "a key longer than fifteen bytes", "short"] {
        var te := tm.Entry(key)
        if tv := te.Value() {
            *tv += 1
        } else {
            _ = try te.Insert(h, 1)
        }
    }
    tl := tm.Len()
    ts := *tm.GetHashed(tm.KeyHash("short"), "short").Must()
    tlong := tm.Has("a key longer than fifteen bytes")
    try Print(w, "text {tl} {ts} {tlong}\n", (tl, ts, tlong))
}

ArenaMap(a: &Arena, w: mut Writer): OutOfMemory|WriteError!void {
    var am := Map[int, int].New(a)
    for i in 0..10 {
        ki := i % 4
        var ae := am.Entry(&ki)
        if v := ae.Value() {
            *v += 1
        } else {
            _ = try ae.Insert(ki, 1)
        }
    }
    k2 := 2
    ag := *am.GetHashed(am.KeyHash(&k2), &k2).Must()
    al := am.Len()
    try Print(w, "arena {al} {ag}\n", (al, ag))
}

Lists(h: &Alloc, w: mut Writer): OutOfMemory|WriteError!void {
    var l := HeapList[int].New(h)
    defer l.Free(h)
    for i in 0..8 {
        try l.Push(h, i)
    }
    r0 := l.SwapRemove(0)
    r7 := l.SwapRemove(l.Len() - 1)
    r2 := l.SwapRemove(2)
    l1 := l.Items()
    try Print(w, "swap {r0} {r7} {r2} {l1}\n", (r0, r7, r2, l1))
    l.Truncate(10)
    l.Truncate(3)
    l2 := l.Items()
    try Print(w, "truncate {l2}\n", (l2))
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    try Maps(sys.heap.Alloc(), mut out)
    try ArenaMap(sys.arena, mut out)
    try Lists(sys.heap.Alloc(), mut out)
    try out.Flush()
}
