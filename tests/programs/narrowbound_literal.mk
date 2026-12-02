// Why: a fn literal written inside `if T is int` reads the bounds of the
// unit's generics as the branch does: a for loop over U: It[T] there gives
// values of int; each instance must take its own branch.
// What: Sum's literal adds what a for loop over its U parameter gives.
// How: Sum is instantiated where its branch holds and where it does not,
// and the results are printed.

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

Sum[T: Plain, U: Plain + It[T]](u: U): int {
    if T is int {
        f := fn(w: U): int {
            var s := 0
            for v in w {
                s = s + v
            }
            return s
        }
        return f(u)
    }
    return -1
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
        return some(true)
    }
}

export Main(sys: &System): WriteError!void {
    a := Sum[int, Count](Count(n: 4))
    b := Sum[bool, Flags](Flags(n: 2))
    try sys.Print("{a} {b}\n", (a, b))
}
