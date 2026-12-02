// Why: an arm that binds a whole E!T scrutinee (`x { }`) gets the E!T itself,
// on a stored result, a call, a generic instance, E!void, through a
// reference, beside ok and err arms, under a guard and as a value.
// What: Main prints one line per form, each run value beside the same
// function's compile-time value (a const, which the evaluator computes).
// How: every function returns an int that names the arm taken and the
// value or error the binding held.

error Bad

Get(n: int): Bad!int {
    if n < 0 {
        fail Bad
    }
    return n
}

Check(n: int): Bad!void {
    if n < 0 {
        fail Bad
    }
}

Make[T: Plain](ok: bool, v: T): Bad!T {
    if !ok {
        fail Bad
    }
    return v
}

Stored(n: int): int {
    var r: Bad!int = Get(n)
    match r {
        x {
            return x else { -1 }
        }
    }
}

Call(n: int): int {
    match Get(n) {
        x {
            return x else { -2 }
        }
    }
}

Generic[T: Plain](ok: bool, v: T, d: T): T {
    match Make[T](ok, v) {
        x {
            return x else { d }
        }
    }
}

Void(n: int): int {
    match Check(n) {
        x {
            x else {
                return -3
            }
            return 3
        }
    }
}

ByRef(n: int): int {
    var r: Bad!int = Get(n)
    match &r {
        x {
            return *x else { -4 }
        }
    }
}

Mixed(n: int): int {
    match Get(n) {
        ok(0) {
            return 1000
        }
        x {
            return x else { -5 }
        }
    }
}

ErrFirst(n: int): int {
    match Get(n) {
        err(_) {
            return -6
        }
        x {
            return 2 * (x else { -600 })
        }
    }
}

Guarded(n: int): int {
    match Get(n) {
        x if n > 3 {
            return 100 + (x else { -700 })
        }
        x {
            return x else { -7 }
        }
    }
}

Value(n: int): int {
    v := match Get(n) {
        x { x else { -8 } }
    }
    return v + 1
}

const KStored: int = Stored(5)
const KStoredErr: int = Stored(-1)
const KCall: int = Call(7)
const KCallErr: int = Call(-1)
const KGenInt: int = Generic[int](true, 9, -9)
const KGenIntErr: int = Generic[int](false, 9, -9)
const KGenStr: str = Generic[str](true, "yes", "no")
const KGenStrErr: str = Generic[str](false, "yes", "no")
const KVoid: int = Void(1)
const KVoidErr: int = Void(-1)
const KByRef: int = ByRef(11)
const KByRefErr: int = ByRef(-1)
const KMixed: int = Mixed(0)
const KMixedOther: int = Mixed(4)
const KMixedErr: int = Mixed(-1)
const KErrFirst: int = ErrFirst(6)
const KErrFirstErr: int = ErrFirst(-1)
const KGuarded: int = Guarded(5)
const KGuardedLow: int = Guarded(2)
const KGuardedErr: int = Guarded(-1)
const KValue: int = Value(10)
const KValueErr: int = Value(-1)

export Main(sys: &System): WriteError!void {
    try sys.Print("stored {a} {b} | {c} {d}\n", (a: Stored(5), b: Stored(-1), c: KStored, d: KStoredErr))
    try sys.Print("call {a} {b} | {c} {d}\n", (a: Call(7), b: Call(-1), c: KCall, d: KCallErr))
    try sys.Print("generic int {a} {b} | {c} {d}\n", (a: Generic[int](true, 9, -9), b: Generic[int](false, 9, -9), c: KGenInt, d: KGenIntErr))
    try sys.Print("generic str {a} {b} | {c} {d}\n", (a: Generic[str](true, "yes", "no"), b: Generic[str](false, "yes", "no"), c: KGenStr, d: KGenStrErr))
    try sys.Print("void {a} {b} | {c} {d}\n", (a: Void(1), b: Void(-1), c: KVoid, d: KVoidErr))
    try sys.Print("byref {a} {b} | {c} {d}\n", (a: ByRef(11), b: ByRef(-1), c: KByRef, d: KByRefErr))
    try sys.Print("mixed {a} {b} {c} | {d} {e} {f}\n", (a: Mixed(0), b: Mixed(4), c: Mixed(-1), d: KMixed, e: KMixedOther, f: KMixedErr))
    try sys.Print("errfirst {a} {b} | {c} {d}\n", (a: ErrFirst(6), b: ErrFirst(-1), c: KErrFirst, d: KErrFirstErr))
    try sys.Print("guarded {a} {b} {c} | {d} {e} {f}\n", (a: Guarded(5), b: Guarded(2), c: Guarded(-1), d: KGuarded, e: KGuardedLow, f: KGuardedErr))
    try sys.Print("value {a} {b} | {c} {d}\n", (a: Value(10), b: Value(-1), c: KValue, d: KValueErr))
}
