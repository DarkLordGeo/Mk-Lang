// Why: the cross-module half of the matchguardref run test: an exported
// generic match and a private one behind an exported wrapper.
// What: Lit (exported, generic), Range (private) and Ranged, its exported
// wrapper: matches whose first guard writes the referent.
// How: Step writes through its mut int and fails; the later arms see 3.

Step(c: mut int): bool {
    *c += 1
    return false
}

export Lit[T](x: int): int {
    var v := x
    r := mut v
    match r {
        2 if Step(r) { return 100 }
        2 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

Range(x: int): int {
    var v := x
    r := mut v
    match r {
        2 if Step(r) { return 100 }
        2..3 { return 200 }
        3 { return 300 }
        _ { return 400 }
    }
}

export Ranged(x: int): int {
    return Range(x)
}
