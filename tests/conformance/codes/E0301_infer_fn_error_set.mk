// verdict: reject E0301
// Why: a function passed as a generic fn-typed argument is called with the
// fn type's error union, so its error set must be the fn type's.
// What: Bound fails with B where Invoke's fn type fails with A.
// How: T is inferred from the argument, and the argument is still judged
// against fn(int): A!int, as Invoke[int](Bound, 7) is.
error A
error B

Bound(n: int): B!int {
    if n > 0 {
        fail B
    }
    return n
}

Invoke[T](f: fn(T): A!int, x: T): A!int {
    return try f(x)
}

Use(): A!int {
    return try Invoke(Bound, 7) // <- E0301
}
