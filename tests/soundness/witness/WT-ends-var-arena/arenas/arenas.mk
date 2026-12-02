// Why: ends on a var parameter proves nothing, since the parameter may hold
// another value by the time the function returns.
//
// What: Moved, Borrowed and Reborrowed, each ending a var arena parameter
// after assigning it another arena.
//
// How: this module is not listed in unsafe_modules.

export Moved(var a: Arena, b: Arena): Arena from a, b ends a { // <- E1102
    t := a
    a = b
    a.Free()
    return t
}

export Borrowed(var a: Arena, b: Arena): (x: Arena, y: Arena) from a, b ends a { // <- E1102
    t := a
    a = b
    a.Reset()
    return (x: t, y: a)
}

export Reborrowed(var a: mut Arena, b: mut Arena) ends a { // <- E1102
    a = b
    a.Reset()
}
