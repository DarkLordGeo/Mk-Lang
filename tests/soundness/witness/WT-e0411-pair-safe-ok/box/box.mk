// A generic pair with no cell of its own: its bytes change through a shared
// borrow only where its argument's do.
export struct Pair[T] {
    export a: T
}

export Pair[T].New(a: T): Pair[T] {
    return Pair[T](a: a)
}

export Pair[T].Peek(&self): int {
    return 1
}
