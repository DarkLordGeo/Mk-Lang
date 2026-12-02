// Why: inside `if T is int` a parameter bounded by It[T] iterates values of
// int, and a parameter bounded by Fields[Get[T]] visits fields whose Value
// is an int; each instance must take its own branch.
// What: Sum adds what a for loop over U: It[T] gives; Total adds the
// Values a fields visit over A: Fields[Get[T]] gives.
// How: each generic is instantiated where its branch holds and where it
// does not, and the results are printed.

interface It[T] {
    Next(mut self): ?T
}

struct Count {
    n: int
}

impl It[int] for Count {
    Next(mut self): ?int {
        if self.n == 0 {
            return none
        }
        self.n = self.n - 1
        return some(self.n)
    }
}

struct Flags {
    n: int
}

impl It[bool] for Flags {
    Next(mut self): ?bool {
        if self.n == 0 {
            return none
        }
        self.n = self.n - 1
        return some(self.n % 2 == 0)
    }
}

Sum[T: Plain, U: Plain + It[T]](u: U): int {
    if T is int {
        var s := 0
        for v in u {
            s = s + v
        }
        return s
    }
    return -1
}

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

struct Two {
    export a: Num
    export b: Num
}

struct Yes {
    on: bool
}

impl Get[bool] for Yes {
    Value(&self): bool {
        return self.on
    }
}

struct One {
    export y: Yes
}

Total[T, A: Plain + Fields[Get[T]]](a: A): int {
    if T is int {
        var s := 0
        for _, v in fields(&a) {
            s = s + v.Value()
        }
        return s
    }
    return -1
}

export Main(sys: &System): WriteError!void {
    a := Sum[int, Count](Count(n: 4))
    b := Sum[bool, Flags](Flags(n: 4))
    two := Two(a: Num(n: 3), b: Num(n: 4))
    c := Total[int, Two](two)
    d := Total[bool, One](One(y: Yes(on: true)))
    try sys.Print("{a} {b} {c} {d}\n", (a, b, c, d))
}
