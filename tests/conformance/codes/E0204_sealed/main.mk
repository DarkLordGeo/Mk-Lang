// verdict: reject E0204
// Why: same-module code must not reach a generator's private representation.
// What: a field access to sealed generator output.
// How: generate the type in the module that tries to read it.
import gens

gen gens.Make()

Read(s: &Slot): int {
    return s.table // <- E0204
}
