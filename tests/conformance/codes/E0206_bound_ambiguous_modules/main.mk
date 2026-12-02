// verdict: reject E0206
// note: bounds from two modules that both declare the method are ambiguous in either order
import ifa
import ifb

F[T: ifa.A + ifb.B](x: &T): int {
    return x.M() // <- E0206
}

G[T: ifb.B + ifa.A](x: &T): int {
    return x.M() // <- E0206
}

export Main(sys: &System): int {
    return F(&5) + G(&5)
}
