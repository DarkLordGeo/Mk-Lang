# Working in the Mk repository

Read [CONTRIBUTING.md](CONTRIBUTING.md) first: it has the repository layout, how to build and test, and the rules every change follows. [doc/README.md](doc/README.md) lists the documentation; `doc/reference.md` and `doc/memory.md` are the language's rules, and [doc/compiler.md](doc/compiler.md) describes the compiler. [AGENTS.md](AGENTS.md) holds the same instructions for other agents.

Beyond CONTRIBUTING: run `go test -p 2` so a test run leaves the machine usable, and follow [Linux tests and WSL](CONTRIBUTING.md#linux-tests-and-wsl) and [timing tests](CONTRIBUTING.md#timing-tests-and-benchmarks) to the letter: an agent breaks them most often.

Two rules keep work moving:

- [Running tests in batches](CONTRIBUTING.md#running-tests-in-batches). While you work, run only the tests that cover your change. A merge runs one batched check. Whole suites run in the rolling gate behind the merges, never per change.
- [Review findings, scope and technical debt](CONTRIBUTING.md#review-findings-scope-and-technical-debt). Only Critical and High findings block. Medium and Low findings go to [TECH-DEBT.md](TECH-DEBT.md), and the work merges.
