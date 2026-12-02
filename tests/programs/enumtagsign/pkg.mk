// Why: a run test of converting enums with a signed tag type in consts needs
// a second module, so the program is a package.
// What: the enumtagsign package, one console binary; module tags holds the
// enums.
// How: the root module imports tags; enumtagsign.cases runs it.
const Package = pkg.Package(
    name: "enumtagsign",
    bins: [pkg.Bin(name: "enumtagsign", root: ".", subsystem: "console")],
)
