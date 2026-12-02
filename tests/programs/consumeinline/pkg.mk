// Why: a run test of inlined consumes of linear structs with no fields, built
// by mk like any user package.
//
// What: the package `consumeinline` with one console bin rooted at this
// directory.
//
// How: main.mk calls the generic leaves of its own module and of the parts
// module; no dependencies, C sources or unsafe modules.

const Package = pkg.Package(
    name: "consumeinline",
    bins: [pkg.Bin(name: "consumeinline", root: ".", subsystem: "console")],
)
