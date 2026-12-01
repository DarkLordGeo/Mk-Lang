// verdict: reject E0603
// rule: R9
// note: private flow inference converges across a 3-function mutual SCC and still rejects returning a short-lived local borrow
StepA(n: int, x: &int): &int {
    if n <= 0 {
        local := 7
        return StepB(n - 1, &local) // <- E0603
    }
    return StepB(n - 1, x)
}

StepB(n: int, x: &int): &int {
    return StepC(n, x)
}

StepC(n: int, x: &int): &int {
    if n <= -2 {
        return x
    }
    return StepA(n - 1, x)
}
