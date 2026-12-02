// Why: aliasswap is a run program of its own package with two modules.
// What: one console bin rooted at the package directory.
// How: the swap module is the subdirectory swap/.
const Package = pkg.Package(
    name: "aliasswap",
    bins: [pkg.Bin(name: "aliasswap", root: ".", subsystem: "console")],
)
