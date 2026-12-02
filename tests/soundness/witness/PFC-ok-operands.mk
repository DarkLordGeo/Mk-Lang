// verdict: ok
// note: module-private functions whose flows are inferred, read where nothing is lost: an operand of a conversion or of `&` whose function infers no flow, and calls of a function or of an instance nested in the operand of `&` or `*`
Second(a: &i32, b: &i32): &i32 {
    return b
}

SecondOf[T](a: &T, b: &T): &T {
    return b
}

Sum(a: &i32, b: &i32): i32 {
    return *a + *b
}

type Q = fn(a: &i32, b: &i32): i32

Run(): i32 {
    x: i32 = 1
    y: i32 = 2
    qs := [Q(Sum), *&Sum]
    g := *&Sum
    h := Q(Sum)
    n := qs[0](&x, &y) + qs[1](&x, &y) + g(&x, &y) + h(&x, &y)
    p := *&Second(&x, &y)
    s := *SecondOf[i32](&x, &y)
    return n + *p + s + **&SecondOf[i32](&x, &y)
}
