// Package manifest for the Mini-LuxJS Crucible VM.

const Package = pkg.Package(
    name: "crucible_jsvm",
    bins: [pkg.Bin(name: "crucible_jsvm", root: "src/main", subsystem: "console")],
    deps: [pkg.Dep(name: "ecmaregex", kit: "ecmaregex")],
    unsafe_modules: ["src/nursery", "src/jit"],
)
