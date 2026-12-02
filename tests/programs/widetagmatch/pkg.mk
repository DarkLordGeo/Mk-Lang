// Why: the run test of matches over enums with 64-bit tags is a package of
// its own, so the driver can build it on each backend.
// What: the package and its one console bin; tests/programs/widetagmatch.cases
// runs it on the LLVM backend in dev and release, and the driver's
// TestWideTagMatchProgramBothBackends runs it on the LLVM and native
// backends; both compare its output with widetagmatch.out.
// How: the bin's root is this directory, main.mk.
const Package = pkg.Package(
    name: "widetagmatch",
    bins: [pkg.Bin(name: "widetagmatch", root: ".", subsystem: "console")],
)
