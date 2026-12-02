# `kits/ecmaregex`

Pure-Mk ECMA-262 backtracking bytecode regular expression engine over `std.text.wtf8` (`Wtf8`) and `[]u16` code units.

## Depend on it

From a toolchain with `kits/` or `MK_KITS`, add `ecmaregex` offline:

```sh
mk install --kit ecmaregex
```

That adds `pkg.Dep(name: "ecmaregex", kit: "ecmaregex")` to `pkg.mk`. Then `import ecmaregex`.

## Features
- Flags: `g` (global), `i` (ignoreCase, Unicode simple fold & legacy BMP), `m` (multiline), `s` (dotAll), `u` (unicode), `v` (unicodeSets), `y` (sticky), `d` (indices).
- Literals, anchors (`^`, `$`, `\b`, `\B`), character classes (`[...]`, `[^...]`, `\d`/`\D`, `\w`/`\W`, `\s`/`\S`, `\p{...}`/`\P{...}`).
- ES2024 `v` (`unicodeSets`): nested classes, `&&` intersection, `--` subtraction, `\q{...}` string disjunctions, Unicode string properties (`Basic_Emoji`, `Emoji_Keycap_Sequence`, `RGI_Emoji_*`, `RGI_Emoji`).
- Quantifiers (`*`, `+`, `?`, `{n}`, `{n,}`, `{n,m}`, lazy `*?`, `+?`, `??`, `{n,m}?`) with exact empty-iteration termination and per-iteration capture clearing.
- Capturing groups, named captures (`(?<name>...)` including duplicate names across separate alternatives), inline modifiers (`(?ims-ims:...)`), numbered & named backreferences (`\1`, `\k<name>`), lookahead (`(?=...)`, `(?!...)`), and full right-to-left lookbehind (`(?<=...)`, `(?<!...)`).
- Results in UTF-16 units: `Match.start`/`end` and capture `Span`s are authoritative. `Match.SliceWtf8(a, input)` returns the matched WTF-8 text: a view of `input` when the span is scalar-aligned, built in `a` when a non-unicode match starts or ends between the two surrogates of a pair.
- Configurable backtracking `step_budget` preventing catastrophic backtracking hangs (`StepBudgetExceeded`).
