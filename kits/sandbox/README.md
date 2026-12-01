# `kits/sandbox`

Cross-target OS sandboxing kit for Mk (`x86_64-windows`, `x86_64-linux`, `aarch64-linux`).

## Depend on it

From a toolchain with `kits/` or `MK_KITS`, add `sandbox` offline:

```sh
mk install --kit sandbox
```

That adds `pkg.Dep(name: "sandbox", kit: "sandbox")` to `pkg.mk`. Then `import sandbox`.

## Capabilities
- **Linux `seccomp-bpf`** (`seccomp.mk`): Classic BPF filter emitter (`SockFilter`), architecture verification (`AUDIT_ARCH_X86_64`, `AUDIT_ARCH_AARCH64`), allow/deny/errno/kill/trap rules, 64-bit syscall argument predicates (`==`, `!=`, `&mask==val`, `<`, `<=`, `>`, `>=`), byte serialization, and kernel installation (`InstallSeccomp`).
- **Linux Landlock** (`landlock.mk`): Filesystem (`FS_*`) and network (`NET_*`) access masks, ABI best-effort clamping (ABI v1–v5), ruleset/path-beneath/net-port builders, and self-restriction (`ApplyLandlock`).
- **Windows Sandboxing** (`winpolicy.mk`):
  - **Job Objects**: active process limits, per-process/job memory limits, CPU time limits, CPU rate hard caps, UI restrictions, `KILL_ON_JOB_CLOSE`, handle queries, and job termination.
  - **Restricted Tokens**: `DISABLE_MAX_PRIVILEGE` / `LUA_TOKEN` / `WRITE_RESTRICTED`, Mandatory Integrity Label (`Untrusted`, `Low`, `Medium`), and restricted/integrity queries.
  - **Process Mitigation Policies**: DEP, ASLR, Dynamic Code prohibition, Strict Handle Checks, Win32k system call lockdown, Extension Point disable, Signature, Font disable, and Image Load policies (`SetProcessMitigationPolicy` / `GetProcessMitigationPolicy`).
