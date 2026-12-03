// Why: an exported type can have a representation private to its generator.
// What: Make, which emits a sealed Slot and its accessor.
// How: seal the run and emit the type and method together.

export Make(g: mut Gen) {
    slot := g.Ident("Slot")
    g.Seal()
    g.Emit(quote {
        export struct $(slot) {
            table: int
        }

        export $(slot).Value(&self): int {
            return self.table
        }
    })
}
