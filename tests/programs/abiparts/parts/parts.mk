// Why: the cross-module half of the abiparts run test: values whose register parts are not
// contiguous in memory, declared and made in one module and read in another.
// What: types whose eightbytes hold one f32 or i32 each after padding (AF, AI, PF, PI, W3, P3),
// one whose high eightbyte is two f32s (V3), the errors Pt3 and E2 whose payloads end in f32s
// sharing that eightbyte with an ok payload, the payloadless error Gone (so an E!T payload is
// alone in its eightbyte), and
// exported functions that make them, fail with them or take them as parameters.
// How: align(8) puts a 4-byte field alone in its eightbyte; every function is called directly.

export error Bad(at: int)

export error Pt3(a: f32, b: f32, c: f32)

export error Gone

export error E2(a: f32, b: f32)

export struct V3 {
    export a: f32
    export b: f32
    export c: f32
}

export align(8) struct AF {
    export x: f32
}

export align(8) struct AI {
    export x: i32
}

export struct PF {
    export a: f32
    export b: AF
}

export struct PI {
    export a: i32
    export b: AI
}

export align(8) struct W3 {
    export x: i32
    export y: AI
}

export struct P3 {
    export a: AI
    export b: AI
    export c: AI
}

export MakeV3(k: int): Bad!V3 {
    if k < 0 {
        fail Bad(at: k)
    }
    f := Cast[f32](k)
    return V3(a: f + 0.5, b: f + 1.5, c: f + 2.5)
}

export MakePF(k: int): PF {
    f := Cast[f32](k)
    return PF(a: f + 0.25, b: AF(x: f + 0.75))
}

export MakePI(k: int): PI {
    return PI(a: Cast[i32](k) + 1, b: AI(x: Cast[i32](k) + 2))
}

export MakeAF(k: int): Bad!AF {
    if k < 0 {
        fail Bad(at: k)
    }
    return AF(x: Cast[f32](k) + 0.5)
}

export MakeAI(k: int): Bad!AI {
    if k < 0 {
        fail Bad(at: k)
    }
    return AI(x: Cast[i32](k) + 7)
}

export MakeW3(k: int): Bad!W3 {
    if k < 0 {
        fail Bad(at: k)
    }
    return W3(x: Cast[i32](k) + 3, y: AI(x: Cast[i32](k) + 4))
}

export MakeP3(k: int): P3 {
    return P3(a: AI(x: Cast[i32](k)), b: AI(x: Cast[i32](k) * 2), c: AI(x: Cast[i32](k) * 3))
}

export Check3(k: int): Pt3!void {
    if k > 0 {
        f := Cast[f32](k)
        fail Pt3(a: f + 0.5, b: f + 1.5, c: f + 2.5)
    }
}

export TryAF(k: int): Gone!AF {
    if k < 0 {
        fail Gone
    }
    return AF(x: Cast[f32](k) + 0.25)
}

export TryAI(k: int): Gone!AI {
    if k < 0 {
        fail Gone
    }
    return AI(x: Cast[i32](k) + 9)
}

export TryW3(k: int): Gone!W3 {
    if k < 0 {
        fail Gone
    }
    return W3(x: Cast[i32](k) + 5, y: AI(x: Cast[i32](k) + 6))
}

export TryV3(k: int): Gone!V3 {
    if k < 0 {
        fail Gone
    }
    f := Cast[f32](k)
    return V3(a: f + 0.25, b: f + 0.5, c: f + 0.75)
}

export PairV3(k: int): E2!V3 {
    f := Cast[f32](k)
    if k < 0 {
        fail E2(a: f - 0.5, b: f - 1.5)
    }
    return V3(a: f + 1.25, b: f + 2.25, c: f + 3.25)
}

export Pt3AF(k: int): Pt3!AF {
    f := Cast[f32](k)
    if k < 0 {
        fail Pt3(a: f, b: f * 2.0, c: f * 3.0)
    }
    return AF(x: f + 0.125)
}

export SumPF(p: PF, q: PF): f32 {
    return p.a + p.b.x * 10.0 + q.a * 100.0 + q.b.x * 1000.0
}

export SumPI(p: PI, q: PI): i32 {
    return p.a + p.b.x * 10 + q.a * 100 + q.b.x * 1000
}
