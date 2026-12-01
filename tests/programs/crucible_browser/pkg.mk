// Package manifest for crucible_browser: HTTP/2 + Brotli + JSON + kits/image + kits/sandbox + SharedRegion + multi-carrier compositor.

const Package = pkg.Package(
    name: "crucible_browser",
    bins: [pkg.Bin(name: "crucible_browser", root: "src/main", subsystem: "console")],
    deps: [
        pkg.Dep(name: "image", kit: "image"),
        pkg.Dep(name: "sandbox", kit: "sandbox"),
    ],
    unsafe_modules: ["src/shm"],
)
