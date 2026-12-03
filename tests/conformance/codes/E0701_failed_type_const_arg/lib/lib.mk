// Why: a const initializer needs to reach a refused generic instance.
// What: Outer calls Inner with its own type argument.
// How: Inner needs an error set to instantiate its type test.

error A

Inner[E: Plain](x: E): int {
    if E is E | A {
        return 1
    }
    return 0
}

/// Returns the value produced by the concrete instance.
export Outer[T: Plain](x: T): int {
    return Inner(x)
}
