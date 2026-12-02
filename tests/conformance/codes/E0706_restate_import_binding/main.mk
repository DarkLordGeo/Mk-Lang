// verdict: reject E0706
// note: a restated clause that names another module's item through an import means that module's item, so a file that binds the callee's word to another module does not meet the callee's clause; right.mk binds it to the callee's and does
import lib
import lim = other

Wrong[const J: int](): int
    requires J >= 0 && J < lim.Lim
{
    return lib.At[J]() // <- E0706
}
