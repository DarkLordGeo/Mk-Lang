// verdict: reject E0101
// note: a contract cannot call a generic function or a generic struct's method whose instance takes an Io, as it cannot call one whose signature names Io
struct Ctx {
    io: Io
    n: int
}

struct Holder[T] {
    v: T
}

Holder[T].Ready(&self): bool {
    return true
}

Ready[T](x: &T): bool {
    return true
}

A(io: &Io, n: int): int
    requires Ready(io) // <- E0101
{
    return n
}

B(c: &Ctx, n: int): int
    requires Ready(c) // <- E0101
{
    return n
}

C(h: &Holder[Io], n: int): int
    requires h.Ready() // <- E0101
{
    return n
}

D(h: &Holder[int], n: int): int
    requires h.Ready()
{
    return n
}
