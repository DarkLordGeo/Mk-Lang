// verdict: reject E1102
// rule: R18
// note: `a` is a var parameter, so `a = b` points it at the other arena and `a.Reset()` ends b's loans, not the caller's; a var parameter never proves `ends`, so the wrapper is a primitive outside an unsafe-permitted module
Rebind(var a: mut Arena, b: mut Arena) ends a { // <- E1102
    a = b
    a.Reset()
}
