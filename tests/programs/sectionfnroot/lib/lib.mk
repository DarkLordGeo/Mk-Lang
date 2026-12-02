// Functions no body calls; only tab's section items name them.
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
