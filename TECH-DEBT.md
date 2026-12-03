# Technical debt

Medium and Low findings go here instead of blocking a merge. [Review findings, scope and technical debt](CONTRIBUTING.md#review-findings-scope-and-technical-debt) in CONTRIBUTING says why. Each item says what is wrong, where to see it and when it was found.

Debt is paid in batches of its own, grouped by area, between milestones. Delete an item in the commit that fixes it. An item that turns out to be Critical or High leaves this list and becomes a task.

## Medium

- **C objects (saved temporaries).** With `-save-temps` and source-based coverage (`-fprofile-instr-generate -fcoverage-mapping`), the private unit work path is recorded in the coverage mapping. As a result:
  - objects and link keys differ between two builds of the same package;
  - static-function profile names carry the absolute source path (`__profc_V_\...\x.c_sfn`).

  `-fprofile-generate` is unaffected. Found 2026-12-03.
- **C objects (saved temporaries).** Concurrent builds that publish cwd-mode intermediates race. A rename onto a file another build just replaced fails with "Access is denied", reported as "did not compile". Two builds can also leave a mixed set (`x.i` from one, `x.s` from the other). Found 2026-12-03.
- **C objects (pre-existing).**
  - Objects built with `-gsplit-dwarf`, `-grecord-command-line` or `--coverage` differ between builds, because the work directory leaks into them.
  - The executable's `DW_AT_dwo_name` points into the deleted work directory.

  Found 2026-12-03.
- **Docs.** `doc/reference.md` says that with `-save-temps=obj` the files stay beside the object in the build directory. They are written into the build's temporary work directory and deleted with it. Found 2026-12-03.
- **Diagnostics.** With a `requires` contract or a fn-type result, E0604's suggestion offers the implied `*x into p` with no fix, where the base offered `x: &T into p`. Found 2026-12-03.
- **LSP.** In a file that starts with a UTF-8 byte-order mark, published diagnostics and quick-fix edits are shifted. Unmerged work: branch `slice/3d-bom`, not verified. Found 2026-12-03.
- **LSP.** The vendored-or-live decision for a path dependency can disagree with the compiler's resolution: open checked roots, membership edits, `vendor/index.txt`. Planned redo: the editor reads the compiler's resolution instead of deriving its own. Earlier work is on `slice/3c-vendor` and `slice/3c-vendor2`. Found 2026-12-02.
- **mk test.** The plain `mk test --std` runner does not judge the `[exit N: text]` suffix of blocks that expect an exit. The Go harnesses re-check raw status and output instead. Unmerged work: `open/3d-redstd-RS3`. Found 2026-12-03.
- **std.window tests.** The clipboard retry rows and `TestWindow_ClipboardContention` hold the clipboard with `OpenClipboard(NULL)`. They fail when another process opens the clipboard the same way. This affects tests only. Found 2026-12-03.
- **std.gpu tests.** The MXCSR row no longer fails when GPU teardown leaves the window live. Other `std.gpu` and `std.window` rows still catch it. Found 2026-12-03.
- **Checker (const generics).** A failed const passed as an explicit const generic argument, as in `Make[N]()` where `N` reads a failed const, adds `E0711 cannot infer` next to the const's own diagnostic. When the const failed in the borrow pass, the E0711 replaces the E0501, so the real error is never shown. `explicitArgs` (`internal/check/expr_call.go`) reads const slots without `typeConstArg` and marks neither `badExplicit` nor `poisoned`. Found 2026-12-03.

## Low

- **C objects.** `cobjSaveTemps` treats the operand of an unlisted separate-argument option as a driver option: `-Xlinker --save-temps` takes the saved-temps path. The object is unchanged. Found 2026-12-03.
- **Types.** A fn type's display string omits its flow clauses, so E0707 and E0312 can print identical signatures for different callbacks. Unmerged work: `slice/3d-tkey`, with open review findings. Found 2026-12-03.
- **Backends.** Small backend debts, found 2026-12-02:
  - backend test ordering;
  - one shared relocation classifier for the LLVM and native backends;
  - the runtime ABI check.
- **Dogfood.** In the cron run-interrupt case, the order of stderr lines races. Found 2026-12-03.
- **Conformance.** The `memory/X18` row's rewrite note does not hold for the copy form. The E0604 suggestion rule is pinned only for the plain `&T` and `&self` shapes. Found 2026-12-03.
- **Checker (const generics).** The method form `h.Get[N]()` reports E0711 even when `N` is a valid foldable const. Found 2026-12-03.
- **Diagnostics.** A const that divides by zero, used in a declaration type or a fn literal, reports E0901 twice, at the use and at the initializer. Found 2026-12-03.
