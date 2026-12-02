// Section consts naming lib's functions; no body reads them.
import lib

const Generic: [1]fn(lib.Pair, int): lib.Trio = [lib.Rec[u16]] section ".mktabg"

const Direct: [2]fn(lib.Pair): lib.Trio = [lib.F, lib.F] section ".mktabp"

export Seed(): int {
    return 1
}
