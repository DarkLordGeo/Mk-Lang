// verdict: reject E0201
// Why: `if N is X` tests a type; a const parameter is a value, and a branch
// on it would never be checked.
// What: a const parameter of a generic owner used as the subject of `is`.
// How: the subject is resolved among the generics in scope; a const one is
// E0201 at the name.
struct Buf[const N: int] {
    b: [N]u8
}

Buf[N].Size(&self): int {
    if N is int { // <- E0201
        return 1
    }
    return 0
}
