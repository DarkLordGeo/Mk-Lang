// A callee whose clause names lim's Lim through its import, and one whose
// clause names its own module's Cap.
import lim

export const Cap: int = lim.Lim

export At[const N: int](): int
    requires N >= 0 && N < lim.Lim
{
    return N
}

export Below[const N: int](): int
    requires N >= 0 && N < Cap
{
    return N
}
