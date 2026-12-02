// verdict: reject E1102
// note: the other forms an ends call takes, each after the var parameter a was assigned another arena: a by-value a moved into Free, a by-value a borrowed mut by Reset (a temporary), and a mut a reborrowed by Reset. Each call ends the other arena, so none proves ends a: E1102 at each signature
Moved(var a: Arena, b: Arena): Arena from a, b ends a { // <- E1102
    t := a
    a = b
    a.Free()
    return t
}

Borrowed(var a: Arena, b: Arena): (x: Arena, y: Arena) from a, b ends a { // <- E1102
    t := a
    a = b
    a.Reset()
    return (x: t, y: a)
}

Reborrowed(var a: mut Arena, b: mut Arena) ends a { // <- E1102
    a = b
    a.Reset()
}
