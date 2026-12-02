// verdict: ok
// rule: R18
// note: the twin of R18_reject_ends_var_param: a var parameter outside `ends` may be assigned, and the parameter in `ends` is reset on every path
Count(var n: int, a: mut Arena) ends a {
    n += 1
    if n > 2 {
        a.Reset()
    } else {
        a.Reset()
    }
}
