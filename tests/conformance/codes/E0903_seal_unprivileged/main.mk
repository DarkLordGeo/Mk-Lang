// verdict: reject E0903
// Why: an ordinary module cannot seal generated output.
// What: a gen line that requests a seal without permission.
// How: invoke a generator from an ordinary imported module.

import gens

gen gens.TrySeal() // <- E0903
