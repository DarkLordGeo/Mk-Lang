// verdict: reject E0701
// Why: `if T is T` holds and narrows nothing, in a fn literal written in
// the branch as in the branch itself; a narrowing of T to T would let a
// linear T meet Plain there and a linear value be copied.
// What: a literal inside `if T is T` passes a value of T to a generic
// asking Plain.
// How: T keeps its own (empty) bounds in the literal, so the call is E0701.
linear struct Ticket {
    seat: int
}

Ticket.Redeem(self): int {
    Ticket(seat) := self
    return seat
}

struct Pair[V] {
    a: V
    b: V
}

Two[V: Plain](v: V): Pair[V] {
    return Pair(a: v, b: v)
}

F[T](x: T): Pair[T] {
    if T is T {
        f := fn(y: T): Pair[T] {
            return Two(y) // <- E0701
        }
        return f(x)
    }
    Panic("unreachable")
}

export Main(sys: &System): WriteError!void {
    p := F(Ticket(seat: 12))
    Pair(a, b) := p
    s := a.Redeem() + b.Redeem()
    try sys.Print("redeemed twice {s}\n", (s))
}
