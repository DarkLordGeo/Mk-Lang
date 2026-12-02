// Why: the witness is a package of its own, so pkg.mk says which of its
// modules may use unsafe code.
//
// What: the package `wt-e0411-cell-field`, with no bins.
//
// How: only cell is listed in unsafe_modules.

const Package = pkg.Package(
    name: "wt-e0411-cell-field",
    unsafe_modules: ["cell"],
)
