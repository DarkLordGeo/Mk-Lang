// Why: the generator must be authorized to seal output.
// What: the test package's manifest.
// How: grant only the generator's module permission.

const Package = pkg.Package(name: "codes", unsafe_modules: ["gens"])
