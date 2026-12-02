// A run test of inlined consumes of linear structs with no fields.
const Package = pkg.Package(
    name: "consumeinline",
    bins: [pkg.Bin(name: "consumeinline", root: ".", subsystem: "console")],
)
