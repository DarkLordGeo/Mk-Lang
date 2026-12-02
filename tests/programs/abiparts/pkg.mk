// A run test of values whose register parts are not contiguous in memory, across direct calls.
const Package = pkg.Package(
    name: "abiparts",
    bins: [pkg.Bin(name: "abiparts", root: ".", subsystem: "console")],
)
