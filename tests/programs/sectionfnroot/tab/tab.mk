// Section items naming lib's functions: a plain function, a generic
// instance, a function behind a slice's data, and a var's value. No body
// reads any of them.
import lib

const Direct: [1]fn(int): int = [lib.Hook] section ".mktabp"

const Generic: [1]fn(u16): u16 = [lib.Gen[u16]] section ".mktabg"

const Nested: []fn(int): int = [lib.Deep] section ".mktabn"

var Cell: fn(int): int = lib.Slot section ".mktabv"

export Seed(): int {
    return 41
}
