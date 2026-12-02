// Why: U+FFFD is a Unicode scalar like any other: a char literal that holds
// it as its three UTF-8 bytes has its value, as the escape naming it does.
// What: Main prints the literal's scalar from a binding, a const, the
// escape, and a match on it.
// How: the literal written raw and as \u{FFFD}, compared and matched.

const Replacement: char = '�'

// Kind names a char: the replacement character or another.
Kind(c: char): str {
    match c {
        '�' {
            return "replacement"
        }
        _ {
            return "other"
        }
    }
}

export Main(sys: &System): WriteError!void {
    raw := '�'
    escaped := '\u{FFFD}'
    n := u32(raw)
    same := raw == escaped && raw == Replacement
    try sys.Print("{n} {same} {k} {o}\n", (n, same, k: Kind(escaped), o: Kind('a')))
}
