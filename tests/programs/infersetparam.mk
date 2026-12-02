// Why: a function passed as a generic fn-typed argument whose error set is
// an error-set parameter is called with the error union of the set that
// parameter is bound to, so the argument's set must be that set.
// What: calls, a construction and a fn type binding its own set, where the
// set parameter is bound by another argument, before or after the fn.
// How: each call is made on a value that succeeds and on one that fails,
// and the results are printed.

error A
error B

Inc(n: int): A!int {
    if n < 0 {
        fail A
    }
    return n + 1
}

Twice(n: int): (B | A)!int {
    if n < 0 {
        fail B
    }
    if n == 0 {
        fail A
    }
    return n * 2
}

Peek(e: &A): int {
    return 0
}

PeekB(e: &B): int {
    return 0
}

Sink(e: A): A!void {
    fail e
}

Call[E](f: fn(int): E!int, s: fn(&E): int, n: int): E!int {
    return try f(n)
}

CallSetFirst[E](s: fn(&E): int, f: fn(int): (E | A)!int, n: int): (E | A)!int {
    return try f(n)
}

struct Box[E] {
    f: fn(int): E!int
    e: E
}

Run[E](b: &Box[E], n: int): E!int {
    return try b.f(n)
}

Apply[E](s: fn(E): E!void, e: E): E!void {
    try s(e)
}

Applied(): int {
    Apply(Sink, A) else {
        return 1
    }
    return 0
}

Called(n: int): int {
    r := Call(Inc, Peek, n) else {
        return -1
    }
    return r
}

CalledSetFirst(n: int): int {
    r := CallSetFirst(PeekB, Twice, n) else {
        return -2
    }
    return r
}

Boxed(n: int): int {
    b := Box(f: Inc, e: A)
    r := Run(&b, n) else {
        return -3
    }
    return r
}

export Main(sys: &System): WriteError!void {
    try sys.Print("{a} {b} {c} {d} {e} {f} {g} {h}\n", (a: Called(41), b: Called(-1), c: CalledSetFirst(5), d: CalledSetFirst(0), e: CalledSetFirst(-3), f: Boxed(6), g: Boxed(-6), h: Applied()))
}
