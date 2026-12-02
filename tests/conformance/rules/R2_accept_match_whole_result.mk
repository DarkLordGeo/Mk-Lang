// verdict: ok
// rule: R2
// note: a match arm that binds the whole E!T of a linear payload (x { }) holds the E!T; handling it with else hands over the payload, which the arm consumes
error F

linear struct Tok {
    id: int
}

Spend(t: Tok): int {
    return match t {
        Tok(id) { id }
    }
}

Make(ok: bool, id: int): F!Tok {
    if !ok {
        fail F
    }
    return Tok(id: id)
}

Whole(ok: bool): int {
    match Make(ok, 7) {
        x {
            t := x else { return -1 }
            return Spend(t)
        }
    }
}

Stored(ok: bool): int {
    var r: F!Tok = Make(ok, 8)
    match r {
        x {
            t := x else { return -2 }
            return Spend(t)
        }
    }
}
