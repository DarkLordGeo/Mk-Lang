// A run test of converting enums with a signed tag type in consts: the
// compile-time value is the run-time value.
const Package = pkg.Package(
    name: "enumtagsign",
    bins: [pkg.Bin(name: "enumtagsign", root: ".", subsystem: "console")],
)
