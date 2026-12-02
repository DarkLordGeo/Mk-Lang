// verdict: reject E1102
// note: the other forms an ends call takes, each after the var parameter a was assigned another arena: a by-value a moved into Free, a by-value a borrowed mut by Reset (a temporary), and a mut a reborrowed by Reset. Each call ends the other arena, so none proves ends a: E1102 at each signature in module arenas, which unsafe_modules does not list
import arenas

Swap(x: mut Arena, y: mut Arena) {
    arenas.Reborrowed(x, y)
}
