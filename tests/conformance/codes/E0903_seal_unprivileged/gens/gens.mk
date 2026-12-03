// Why: the permission check belongs to the generator run.
// What: a generator that requests a seal.
// How: call Seal on the run's Gen handle.

/// Requests a seal on this run's output.
export TrySeal(g: mut Gen) {
    g.Seal()
}
