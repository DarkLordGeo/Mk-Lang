// Why: a module outside unsafe_modules may not define a primitive, so it may
// not end a var parameter it has pointed elsewhere.
//
// What: Wrap, which ends o after pointing it at other.
//
// How: this module is not listed in unsafe_modules.

import holds

export Wrap(var o: mut holds.O, other: mut holds.O) ends o { // <- E1102
    o = other
    o.Clear()
}
