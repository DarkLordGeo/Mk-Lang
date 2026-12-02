// verdict: reject E0206
// note: a method that two bounds of a type parameter declare has no one meaning, whatever the order of the bounds
interface A {
    M(&self): int
}

interface B {
    M(&self): int
}

interface C {
    K(&self): int
}

F[T: A + B](x: &T): int {
    return x.M() // <- E0206
}

G[T: B + A](x: &T): int {
    return x.M() // <- E0206
}

H[T: A + C](x: &T): int {
    return x.M() + x.K()
}
