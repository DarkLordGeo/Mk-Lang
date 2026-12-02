// verdict: reject E0101
// note: a contract cannot call a function whose parameter holds an Io inside a struct, an optional, a record or a generic argument, as it cannot call one that takes the Io itself
struct Ctx {
    io: Io
    n: int
}

struct Holder[T] {
    v: T
}

Ready(c: &Ctx): bool {
    return c.n > 0
}

Live(io: ?Io): bool {
    return io.IsSome()
}

Pair(r: (io: Io, n: int)): bool {
    return r.n > 0
}

Held(h: &Holder[Io]): bool {
    return true
}

Positive(n: int): bool {
    return n > 0
}

A(c: &Ctx, n: int): int
    requires Ready(c) // <- E0101
{
    return n
}

B(io: ?Io, n: int): int
    requires Live(io) // <- E0101
{
    return n
}

C(io: Io, n: int): int
    requires Pair((io: io, n: n)) // <- E0101
{
    return n
}

D(h: &Holder[Io], n: int): int
    requires Held(h) // <- E0101
{
    return n
}

E(c: &Ctx, n: int): int
    requires Positive(c.n)
{
    return n
}
