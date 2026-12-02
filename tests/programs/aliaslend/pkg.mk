// Why: aliaslend is a run program of its own package.
// What: one console bin rooted at the package directory.
// How: main.mk holds every pattern.
const Package = pkg.Package(
    name: "aliaslend",
    bins: [pkg.Bin(name: "aliaslend", root: ".", subsystem: "console")],
)
