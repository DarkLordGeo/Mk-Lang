// Why: `if T is T` always holds and `if T is U { if U is T { .. } }` holds
// when T and U are one type; a bound of a type parameter that names a
// narrowed parameter (U: Get[T] inside `if T is int`) reads as the branch
// reads T. Each instance must take its own branch.
// What: Read calls a method of U's bound and passes U to a generic asking
// Get[int], inside `if T is int`; Same and Swap test a parameter against
// itself, directly and through a chain; K folds them at compile time.
// How: each generic is instantiated where its branch holds and where it
// does not, and the results are printed.

interface Get[T] {
    Value(&self): T
}

struct Num {
    n: int
}

impl Get[int] for Num {
    Value(&self): int {
        return self.n
    }
}

struct Wide {
    n: i64
}

impl Get[i64] for Wide {
    Value(&self): i64 {
        return self.n
    }
}

struct Opt {
    n: ?int
}

impl Get[?int] for Opt {
    Value(&self): ?int {
        return self.n
    }
}

Want[V: Get[int]](v: &V): int {
    return v.Value() * 10
}

Read[T, U: Get[T]](x: &U): int {
    if T is int {
        return x.Value() + 1 + Want(x)
    }
    return -1
}

ReadOpt[T, U: Get[?T]](x: &U): int {
    if T is int {
        return (x.Value() else { 7 }) + 100
    }
    return -2
}

Same[T: Plain](x: T): int {
    if T is T {
        return 1
    }
    return 0
}

Swap[T: Plain, U: Plain](x: T): int {
    if T is U {
        if U is T {
            return 2
        }
        return 3
    }
    return 4
}

const K: int = Same[u8](1) + Swap[int, int](1) * 10 + Swap[int, u8](1) * 100 + Read[int, Num](&Num(n: 4)) * 1000

export Main(sys: &System): WriteError!void {
    a := Read[int, Num](&Num(n: 4))
    b := Read[i64, Wide](&Wide(n: 4))
    c := ReadOpt[int, Opt](&Opt(n: some(5)))
    d := ReadOpt[int, Opt](&Opt(n: none))
    try sys.Print("{a} {b} {c} {d}\n", (a, b, c, d))
    e := Same[u8](1)
    f := Same[str]("s")
    g := Swap[int, int](1)
    h := Swap[int, u8](1)
    try sys.Print("{e} {f} {g} {h} {K}\n", (e, f, g, h, K))
}
