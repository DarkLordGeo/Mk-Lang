// Why: the witness is a package of its own, so pkg.mk says which of its
// modules may use unsafe code.
//
// What: the package `wt-ends-var-rebind`, with no bins.
//
// How: only holds is listed in unsafe_modules.

const Package = pkg.Package(
    name: "wt-ends-var-rebind",
    unsafe_modules: ["holds"],
)
