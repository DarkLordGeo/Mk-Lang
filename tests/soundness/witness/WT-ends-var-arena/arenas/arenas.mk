// Wrappers that end a var parameter after assigning it another arena. This
// module is not listed in unsafe_modules.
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
