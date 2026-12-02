// verdict: reject E0706
// note: which module an imported callee's file binds a word to is not in its contract, so its clause that names an item through that import (lim.Lim) cannot be judged, even here where lim is the callee's lim; right.mk restates a clause that names the callee module's own item
import lib
import lim

Wrong[const J: int](): int
    requires J >= 0 && J < lim.Lim
{
    return lib.At[J]() // <- E0706
}
