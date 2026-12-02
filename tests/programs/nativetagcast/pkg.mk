// Why: the run test of signed-tag enum matches and checked float casts into
// u64-tagged enums is a package of its own.
// What: the package and its one console bin; tests/programs/nativetagcast.cases
// runs it on the LLVM backend in dev and release and compares its output.
// How: the bin's root is this directory, main.mk.
const Package = pkg.Package(
    name: "nativetagcast",
    bins: [pkg.Bin(name: "nativetagcast", root: ".", subsystem: "console")],
)
