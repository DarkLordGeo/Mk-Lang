#!/usr/bin/env bash
# Why: heavy test packages (internal/driver, internal/corpus, internal/lsp)
# take most of a CI run when executed serially in a single job, so a run lasts
# as long as the slowest package. Splitting them across LPT-balanced shards
# keeps every shard's wall time tight without ever dropping a test.
#
# What: runs `go test` over every package but std, the way the CI and
# release jobs do, and prints each log and a summary. CI_MODE picks how:
#
#   phased (the default) runs everything on one machine, in phases.
#   shard runs shard SHARD_INDEX (0 to SHARD_COUNT-1) of SHARD_PKG (default
#     ./internal/driver) using LPT weights from SHARD_WEIGHTS (default
#     driver-weights.txt, resolved relative to tools/ci/), with -v -p 1
#     -parallel SHARD_PARALLEL (default DRIVER_PARALLEL or 4). Set
#     SHARD_INCLUDE_FUZZ=1 to append ^Fuzz targets to shard 0. When SHARD_MEM
#     is non-empty, runs with GOMEMLIMIT=$SHARD_MEM; when empty, unsets
#     GOMEMLIMIT (preserving driver's existing behavior). Set TEST_SHORT=1 to
#     pass -short to go test.
#   driver is an alias for shard with default SHARD_PKG=./internal/driver and
#     SHARD_WEIGHTS=driver-weights.txt.
#   others runs PKGS (a list of import paths), or when PKGS is empty every
#     package but std, internal/driver and EXCLUDE_PKGS, with -p OTHER_P.
#     When OTHERS_MEM is non-empty, runs with GOMEMLIMIT=$OTHERS_MEM.
#     Set TEST_SHORT=1 to pass -short to go test for every package in PKGS.
#     The packages of SHORT_PKGS among them run in a second `go test`, with
#     -short: tools/bench's full tests build cells with whatever C, Rust and
#     MSVC toolchains the machine has, which a hosted image does not match.
#
# How, in phased mode: phase 1 runs ALONE_TESTS of internal/driver by
# themselves (tests that need most of the machine's memory). Phase 2 runs
# the rest of internal/driver as DRIVER_SHARDS processes, each with every
# LPT-balanced shard, beside one `go test -p OTHER_P` over the other packages
# except LAST_PKGS. Phase 3 runs LAST_PKGS one at a time. Each phase sets
# GOMEMLIMIT from ALONE_MEM, SHARD_MEM or LAST_MEM when given. The sharded
# runs are verbose, so the summary can list the slowest tests. TEST_TIMEOUT
# is each `go test -timeout` (default 3h). DRY_RUN=1 prints the commands.

set -u
timeout=${TEST_TIMEOUT:-3h}
shards=${DRIVER_SHARDS:-1}
otherp=${OTHER_P:-4}
alone=${ALONE_TESTS:-}
last=${LAST_PKGS:-}
logs="${RUNNER_TEMP:-${TMPDIR:-/tmp}}/test-logs"
mkdir -p "$logs"
driver=mk/internal/driver
status=0
started=$(date +%s)

# run NAME MEM CMD...: runs CMD with GOMEMLIMIT=MEM (if MEM is set), output to
# NAME's log, and records a failure.
run() {
    local name=$1 mem=$2
    shift 2
    if [ "${DRY_RUN:-}" = 1 ]; then
        echo "[$name] GOMEMLIMIT=${mem:-unset} $*" | cut -c1-200
        return 0
    fi
    if [ -n "$mem" ]; then
        GOMEMLIMIT=$mem "$@" >"$logs/$name.log" 2>&1
    else
        "$@" >"$logs/$name.log" 2>&1
    fi
    local rc=$?
    echo "$rc" >"$logs/$name.rc"
    echo "$(date +%H:%M:%S) $name finished: exit $rc"
}

phase() { echo "== $1 ($(( $(date +%s) - started ))s in)"; }

# failures LOG...: the failure and panic lines of the logs.
failures() { grep -h -E '^(--- FAIL|FAIL|panic:)' "$@" | head -100; }

# slowest PKG LOG...: the 40 slowest top-level tests in verbose shard logs.
slowest() {
    local pkg=$1
    shift
    echo "== the 40 slowest top-level tests of $pkg"
    grep -h -E '^--- (PASS|FAIL|SKIP): (Test|Fuzz)[^ /]+ \([0-9.]+s\)' "$@" |
        tr -d '\r' |
        sed -E 's/^--- [A-Z]+: ([^ ]+) \(([0-9.]+)s\).*/\2 \1/' | sort -rn | head -40
}

# shard_lpt SHARD_COUNT SHARD_INDEX [WEIGHTS_FILE]: assigns tests from stdin to
# shards using Longest-Processing-Time-First (LPT) bin packing with optional
# weights (resolved relative to tools/ci/ when not absolute; unlisted tests
# default to weight 1.0) and prints the tests assigned to SHARD_INDEX.
shard_lpt() {
    local count=$1 index=$2
    local weights_arg=${3:-driver-weights.txt}
    local weights_file=""
    if [ -n "$weights_arg" ]; then
        case "$weights_arg" in
            /*|[A-Za-z]:*) weights_file=$weights_arg ;;
            *) weights_file="$(cd "$(dirname "$0")" && pwd)/$weights_arg" ;;
        esac
        if [ ! -f "$weights_file" ]; then
            echo "warning: weights file not found: $weights_file" >&2
            weights_file=""
        fi
    fi
    awk -v n="$count" -v target="$index" -v wf="$weights_file" '
        BEGIN {
            if (wf != "") {
                while ((getline line < wf) > 0) {
                    sub(/\r$/, "", line)
                    sub(/#.*/, "", line)
                    if (split(line, f) >= 2 && f[1] + 0 > 0) {
                        w[f[2]] = f[1] + 0
                    }
                }
                close(wf)
            }
            for (i = 0; i < n; i++) load[i] = 0.0
        }
        {
            sub(/\r$/, "")
            name = $1
            if (name == "") next
            tests[++nt] = name
            wt[nt] = (name in w) ? w[name] : 1.0
        }
        END {
            # Sort descending by weight, then ascending by name for determinism.
            for (i = 2; i <= nt; i++) {
                kn = tests[i]; kw = wt[i]; j = i - 1
                while (j >= 1 && (wt[j] < kw || (wt[j] == kw && tests[j] > kn))) {
                    tests[j + 1] = tests[j]; wt[j + 1] = wt[j]; j--
                }
                tests[j + 1] = kn; wt[j + 1] = kw
            }
            for (i = 1; i <= nt; i++) {
                best = 0
                for (s = 1; s < n; s++) {
                    if (load[s] < load[best]) best = s
                }
                load[best] += wt[i]
                if (best == target) print tests[i]
            }
        }
    '
}

case ${CI_MODE:-phased} in
phased) ;;
driver|shard)
    count=${SHARD_COUNT:-}
    index=${SHARD_INDEX:-}
    if ! [[ $count =~ ^[1-9][0-9]*$ && $index =~ ^[0-9]+$ ]] || [ "$index" -ge "$count" ]; then
        echo "CI_MODE=$CI_MODE needs SHARD_COUNT >= 1 and 0 <= SHARD_INDEX < SHARD_COUNT (got '$count', '$index')"
        exit 2
    fi
    pkg=${SHARD_PKG:-./internal/driver}
    weights=${SHARD_WEIGHTS:-driver-weights.txt}
    parallel=${SHARD_PARALLEL:-${DRIVER_PARALLEL:-4}}
    mem=${SHARD_MEM:-}
    include_fuzz=${SHARD_INCLUDE_FUZZ:-0}
    # go test -list compiles the test binary: a build failure fails the shard.
    list=$(go test -list . "$pkg") || { echo "$list"; exit 1; }
    list=$(printf '%s\n' "$list" | tr -d '\r')
    selected=$(printf '%s\n' "$list" | grep '^Test' | shard_lpt "$count" "$index" "$weights")
    if [ "$include_fuzz" = 1 ] && [ "$index" = 0 ]; then
        fuzz=$(printf '%s\n' "$list" | grep '^Fuzz' || true)
        if [ -n "$fuzz" ]; then
            if [ -n "$selected" ]; then
                selected=$(printf '%s\n%s\n' "$selected" "$fuzz")
            else
                selected=$fuzz
            fi
        fi
    fi
    group=$(printf '%s\n' "$selected" | grep -v '^$' | paste -sd '|' -)
    if [ -z "$group" ]; then
        echo "$pkg shard $index of $count has no tests"
        exit 0
    fi
    short_flag=()
    [ "${TEST_SHORT:-}" = 1 ] && short_flag=(-short)
    test_count=$(printf '%s\n' "$group" | tr '|' '\n' | wc -l | tr -d ' ')
    echo "== $pkg shard $index of $count: $test_count tests${short_flag:+ (short)}"
    cmd=(go test -count=1 ${short_flag[@]+"${short_flag[@]}"} -v -p 1 -parallel "$parallel" -timeout "$timeout" -run "^(${group})$" "$pkg")
    if [ "${DRY_RUN:-}" = 1 ]; then
        echo "GOMEMLIMIT=${mem:-unset} ${cmd[*]}" | cut -c1-200
        printf '%s\n' "$group" | tr '|' '\n'
        exit 0
    fi
    log_name="$(basename "$pkg")-$index"
    if [ -n "$mem" ]; then
        env "GOMEMLIMIT=$mem" "${cmd[@]}" 2>&1 | tee "$logs/$log_name.log"
    else
        env -u GOMEMLIMIT "${cmd[@]}" 2>&1 | tee "$logs/$log_name.log"
    fi
    rc=${PIPESTATUS[0]}
    echo "== summary: exit $rc"
    failures "$logs/$log_name.log"
    slowest "$pkg" "$logs/$log_name.log"
    exit "$rc"
    ;;
others)
    if [ -n "${PKGS:-}" ]; then
        pkgs=$(printf '%s\n' $PKGS)
    else
        all=$(go list ./... | tr -d '\r' | grep -v '^mk/std$') || exit 1
        pkgs=$(printf '%s\n' "$all" | grep -v -x "$driver")
        for p in ${EXCLUDE_PKGS:-}; do pkgs=$(printf '%s\n' "$pkgs" | grep -v -x "$p" || true); done
    fi
    short=
    for p in ${SHORT_PKGS:-}; do
        if printf '%s\n' "$pkgs" | grep -q -x "$p"; then
            pkgs=$(printf '%s\n' "$pkgs" | grep -v -x "$p" || true)
            short="$short $p"
        fi
    done
    short_flag=()
    [ "${TEST_SHORT:-}" = 1 ] && short_flag=(-short)
    mem=${OTHERS_MEM:-}
    # $pkgs and $short unquoted: one argument per package.
    cmd=(go test -count=1 ${short_flag[@]+"${short_flag[@]}"} -p "$otherp" -timeout "$timeout" $pkgs)
    scmd=(go test -count=1 -short -p "$otherp" -timeout "$timeout" $short)
    if [ "${DRY_RUN:-}" = 1 ]; then
        [ -n "$pkgs" ] && echo "GOMEMLIMIT=${mem:-unset} ${cmd[*]}"
        [ -n "$short" ] && echo "GOMEMLIMIT=${mem:-unset} ${scmd[*]}"
        exit 0
    fi
    rc=0
    : >"$logs/others.log"
    if [ -n "$pkgs" ]; then
        if [ -n "$mem" ]; then
            env "GOMEMLIMIT=$mem" "${cmd[@]}" 2>&1 | tee -a "$logs/others.log"
        else
            "${cmd[@]}" 2>&1 | tee -a "$logs/others.log"
        fi
        rc=${PIPESTATUS[0]}
    fi
    if [ -n "$short" ]; then
        if [ -n "$mem" ]; then
            env "GOMEMLIMIT=$mem" "${scmd[@]}" 2>&1 | tee -a "$logs/others.log"
        else
            "${scmd[@]}" 2>&1 | tee -a "$logs/others.log"
        fi
        src=${PIPESTATUS[0]}
        [ "$rc" = 0 ] && rc=$src
    fi
    echo "== summary: exit $rc"
    failures "$logs/others.log"
    exit "$rc"
    ;;
*)
    echo "CI_MODE is '$CI_MODE'; it must be phased, driver, shard or others"
    exit 2
    ;;
esac

all=$(go list ./... | tr -d '\r' | grep -v '^mk/std$') || exit 1
others=$(printf '%s\n' "$all" | grep -v -x "$driver")
for p in $last; do others=$(printf '%s\n' "$others" | grep -v -x "$p" || true); done

if [ -n "$alone" ]; then
    phase "phase 1: $driver tests that run alone"
    run driver-alone "${ALONE_MEM:-}" go test -count=1 -v -p 1 -timeout "$timeout" -run "^(${alone})$" ./internal/driver
fi

phase "phase 2: $driver in $shards shards, other packages with -p $otherp"
tests=$(go test -list . ./internal/driver | tr -d '\r' | grep '^Test')
if [ -n "$alone" ]; then tests=$(printf '%s\n' "$tests" | grep -v -x -E "$alone" || true); fi
for ((i = 0; i < shards; i++)); do
    group=$(printf '%s\n' "$tests" | shard_lpt "$shards" "$i" | paste -sd '|' -)
    [ -z "$group" ] && continue
    run "driver-$i" "${SHARD_MEM:-}" go test -count=1 -v -p 1 -timeout "$timeout" -run "^(${group})$" ./internal/driver &
done
run others "${SHARD_MEM:-}" go test -count=1 -p "$otherp" -timeout "$timeout" $others &
wait

if [ -n "$last" ]; then
    phase "phase 3: $last, one at a time"
    run last "${LAST_MEM:-}" go test -count=1 -p 1 -timeout "$timeout" $last
fi

[ "${DRY_RUN:-}" = 1 ] && exit 0
phase "done"
for f in "$logs"/*.log; do
    name=$(basename "$f" .log)
    echo "::group::$name"
    cat "$f"
    echo "::endgroup::"
done
echo "== summary"
for f in "$logs"/*.rc; do
    name=$(basename "$f" .rc)
    rc=$(cat "$f")
    echo "$name: exit $rc"
    [ "$rc" != 0 ] && status=1
done
failures "$logs"/*.log
slowest "$driver" "$logs"/driver-*.log
exit $status
