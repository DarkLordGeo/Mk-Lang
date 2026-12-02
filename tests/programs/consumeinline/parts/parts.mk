// Why: a by-value pattern that takes apart a linear struct with no fields
// ends it with a consume of its place; a release build inlines small generic
// leaves and cleans the result, and the consume must come through both on
// the inlined locals.
// What: parts' exported linear structs (Box's fields exported, Nest's private
// and built by Wrap) and the generic leaves that take them apart: a field, a
// nested field and a whole value.
// How: each leaf is one block of a few statements, so a release build
// inlines every call of it.

export linear struct Unit {}

export linear struct Box[T] {
    export u: Unit
    export v: T
}

export linear struct Nest[T] {
    b: Box[T]
    k: int
}

export Open[T](b: Box[T]): T {
    Box(u: Unit(), v) := b
    return v
}

export Wrap[T](v: T, k: int): Nest[T] {
    return Nest[T](b: Box[T](u: Unit(), v: v), k: k)
}

export Dig[T](n: Nest[T]): T {
    Nest(b: Box(u: Unit(), v), k: _) := n
    return v
}

export Drop[T](u: Unit, x: T): T {
    Unit() := u
    return x
}
