// Why: a generic struct with no cell of its own is no cell, whatever its
// argument and whatever modules pkg.mk lets use unsafe code.
//
// What: Pair, with New and Peek.
//
// How: Pair's bytes change through a shared borrow only where its argument's
// do. This module is not listed in unsafe_modules.

export struct Pair[T] {
    export a: T
}

export Pair[T].New(a: T): Pair[T] {
    return Pair[T](a: a)
}

export Pair[T].Peek(&self): int {
    return 1
}
