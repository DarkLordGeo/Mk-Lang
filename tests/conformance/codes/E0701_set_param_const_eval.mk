// verdict: reject E0701
// Why: V's body writes E as an error, so V has no instance for a type that
// is no set; a const's evaluation reaches V[int] through Outer, where no
// check reads V's body.
// What: N's initializer calls Outer(1), whose body calls V with an int.
// How: the evaluation stops when it needs V[int], and the const reports
// E0701 at its name.
error A

V[E: Plain](x: E): int {
    if E is E | A {
        return 1
    }
    return 0
}

Outer[T: Plain](x: T): int {
    return V(x) + 10
}

const N: int = Outer(1) // <- E0701
