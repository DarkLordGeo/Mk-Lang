// Why: each way a section item can name a function must keep it linked.
// What: section items naming lib's functions: a plain function (Direct), a
// generic instance (Generic), a function behind a slice's data (Nested),
// and a var's value (Cell); and Seed, which app calls.
// How: no body reads any of the section items.
import lib

const Direct: [1]fn(int): int = [lib.Hook] section ".mktabp"

const Generic: [1]fn(u16): u16 = [lib.Gen[u16]] section ".mktabg"

const Nested: []fn(int): int = [lib.Deep] section ".mktabn"

var Cell: fn(int): int = lib.Slot section ".mktabv"

export Seed(): int {
    return 41
}
