// Why: the witness is a package of its own, so pkg.mk says which of its
// modules may use unsafe code.
//
// What: the package `wt-e0411-pair-unsafe-ok`, with no bins.
//
// How: only box is listed in unsafe_modules.

const Package = pkg.Package(
    name: "wt-e0411-pair-unsafe-ok",
    unsafe_modules: ["box"],
)
