// verdict: ok
// note: module-private functions whose flows are inferred, used as values where nothing is lost: a local bound to one is called by its item, a fn type that declares the flow covers it, and one with no flow fits its own fn type anywhere
Second(a: &i32, b: &i32): &i32 {
    return b
}

Sum(a: &i32, b: &i32): i32 {
    return *a + *b
}

Apply(g: fn(a: &i32, b: &i32): &i32 from b, a: &i32, b: &i32): &i32 from b {
    return g(a, b)
}

Run(): i32 {
    x: i32 = 1
    y: i32 = 2
    f := Second
    r := f(&x, &y)
    g: fn(a: &i32, b: &i32): &i32 from b = Second
    s := g(&x, &y)
    t := Apply(Second, &x, &y)
    sums := [Sum, Sum]
    o := some(Sum)
    var n := sums[1](&x, &y)
    if h := o {
        n += h(&x, &y)
    }
    return *r + *s + *t + n + *Second(&x, &y)
}
