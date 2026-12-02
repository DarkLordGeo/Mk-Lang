// verdict: reject E0206
// Why: a for loop over a value of a type parameter calls Next; when two
// bounds declare it the loop has no one meaning, whatever their order.
// What: loops over T: A + B and T: B + A, both declaring Next, and over
// T: A alone.
// How: the loop's Next is looked up among every interface bound; two
// distinct bounds declaring it are E0206 at the looped value.
interface A {
    Next(mut self): ?int
}

interface B {
    Next(mut self): ?int
}

F[T: A + B + Plain](x: T): int {
    var n := 0
    for v in x { // <- E0206
        n += v
    }
    return n
}

G[T: B + A + Plain](x: T): int {
    var n := 0
    for v in x { // <- E0206
        n += v
    }
    return n
}

H[T: A + Plain](x: T): int {
    var n := 0
    for v in x {
        n += v
    }
    return n
}
