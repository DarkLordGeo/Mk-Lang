// Why: the witness is a package of its own, so pkg.mk says which of its
// modules may use unsafe code.
//
// What: the package `wt-e0411-pair-safe-ok`, with no bins.
//
// How: no module is listed in unsafe_modules.

const Package = pkg.Package(
    name: "wt-e0411-pair-safe-ok",
)
