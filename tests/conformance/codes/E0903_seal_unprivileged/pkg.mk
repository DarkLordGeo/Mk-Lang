// Why: the generator must run without an unsafe grant.
// What: the test package's manifest.
// How: leave unsafe_modules empty.

const Package = pkg.Package(name: "codes", unsafe_modules: [])
