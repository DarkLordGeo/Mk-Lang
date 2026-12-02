// kits/sandbox on a live Linux kernel: a seccomp filter reaches threads that
// were running before it was installed, the compute preset keeps the runtime
// working, and Landlock refuses a process that runs more than one thread. The
// app module calls raw system calls, so it is in unsafe_modules.
// sandboxlinux.cases beside this directory runs it on x86_64-linux only.
const Package = pkg.Package(
    name: "sandboxlinux",
    bins: [pkg.Bin(name: "sandboxlinux", root: "app", subsystem: "console")],
    deps: [pkg.Dep(name: "sandbox", kit: "sandbox")],
    unsafe_modules: ["app"],
    replace: [pkg.Dep(name: "kit:sandbox", path: "../../../kits/sandbox")],
)
