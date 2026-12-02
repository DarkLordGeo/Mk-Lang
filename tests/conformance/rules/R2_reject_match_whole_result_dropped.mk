// verdict: reject E0402
// rule: R2
// note: a match arm that binds the whole E!T of a linear payload (x { }) holds the E!T; a payload handed over by else and then dropped is not consumed
error F

linear struct Tok {
    id: int
}

Make(ok: bool, id: int): F!Tok {
    if !ok {
        fail F
    }
    return Tok(id: id)
}

Dropped(ok: bool): int {
    match Make(ok, 7) {
        x {
            t := x else { return -1 } // <- E0402
            return t.id
        }
    }
}
