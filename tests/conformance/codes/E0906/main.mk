// verdict: reject E0906
// note: gen chaining is bounded at 2 passes, so a type only a stage-4b gen line declares is E0906
import gens

gen gens.Make()

gen gens.Wrap(Made)

gen gens.Look(Wrapped) // <- E0906
