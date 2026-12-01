// Package manifest for crucible_metaprog: comptime eval vs runtime parity suite.

const Package = pkg.Package(
    name: "crucible_metaprog",
    bins: [pkg.Bin(name: "crucible_metaprog", root: "src/main", subsystem: "console")],
)
