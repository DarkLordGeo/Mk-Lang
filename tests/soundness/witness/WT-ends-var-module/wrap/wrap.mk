// Wrap ends o after pointing it at other; this module is not listed in
// unsafe_modules, so it may not define such a primitive.
import holds

export Wrap(var o: mut holds.O, other: mut holds.O) ends o { // <- E1102
    o = other
    o.Clear()
}
