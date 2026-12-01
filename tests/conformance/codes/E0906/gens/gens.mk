export Make(g: mut Gen) {
    g.Emit(quote {
        struct Made {
            n: int
        }
    })
}

export Wrap(g: mut Gen, t: Type) {
    g.Emit(quote {
        struct Wrapped {
            item: $(t.Name())
        }
    })
}

export Look(g: mut Gen, t: Type) {
}
