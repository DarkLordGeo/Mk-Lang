// Why: functions that only section items name, so nothing but those items
// can bring them into the build.
// What: Hook, Gen (generic), Deep and Slot.
// How: no body calls them; only tab's section items name them.
export Hook(x: int): int {
    return x * 3 + 1
}

export Gen[T](x: T): T {
    return x
}

export Deep(x: int): int {
    return x - 5
}

export Slot(x: int): int {
    return x * x
}
