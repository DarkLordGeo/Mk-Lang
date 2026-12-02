#!/usr/bin/env bash
# Why: the Go runner of tests/programs (internal/corpus) knows two targets,
# x86_64-windows and x86_64-linux; on a macOS or AArch64 host the programs
# must still be built and run natively, with their output compared.
#
# What: builds every program of tests/programs that has a case for
# x86_64-linux (the POSIX cases), dev and release, for the host target, runs
# each such case in a fresh directory with its arguments, files and
# standard input, and compares standard output, standard error (up to a
# backtrace) and the exit status with the case's files. Prints one line per
# case and exits 1 if any failed. SKIP_PROGRAMS (space-separated) names
# programs left out, such as the x86-specific ones on aarch64.
#
# How: reads the .cases format of internal/corpus/cases.go (case, profile,
# target, args with double quotes, files, stdin, stdout, stderr, exit,
# timeout). The mk binary is built once (or reused from MK_TEST_EXE/MK_EXE),
# std.core is pre-warmed into MK_CACHE once for dev and release, and programs
# build and run in a bounded parallel pool with deterministic sorted output.
set -u

root=$(cd "$(dirname "$0")/../.." && pwd)
work=${RUNNER_TEMP:-${TMPDIR:-/tmp}}/mk-programs
rm -rf "$work"
mkdir -p "$work/bin" "$work/results" "$work/run"
export MK_CACHE="${MK_CACHE:-$work/mkcache}"
mkdir -p "$MK_CACHE"

mk=${MK_TEST_EXE:-${MK_EXE:-}}
if [ -z "$mk" ] || [ ! -x "$mk" ]; then
  mk="$work/bin/mk"
  (cd "$root" && go build -o "$mk" ./cmd/mk) || exit 1
fi
progs="$root/tests/programs"
skip=" ${SKIP_PROGRAMS:-} "
jobs=${PROGRAMS_JOBS:-4}

# Pre-warm std.core in MK_CACHE once (dev and release in parallel) so worker
# processes do not all cold-compile std simultaneously.
if [ -f "$progs/hello.mk" ]; then
  "$mk" build -o "$work/bin/_warm-dev" "$progs/hello.mk" >/dev/null 2>&1 &
  p_dev=$!
  "$mk" build --release -o "$work/bin/_warm-rel" "$progs/hello.mk" >/dev/null 2>&1 &
  p_rel=$!
  wait "$p_dev" "$p_rel"
  rm -f "$work/bin/_warm-dev" "$work/bin/_warm-rel"
fi

# drop_bt prints its file up to a line starting "backtrace:", as
# internal/corpus's DropBacktrace compares.
drop_bt() {
  awk '/^backtrace:/ { exit } { print }' "$1"
}

run_program_cases() {
  local cases=$1 name=$2
  local log="$work/results/$name.log"
  local rcfile="$work/results/$name.counts"
  local pass=0 fail=0

  case "$skip" in *" $name "*)
    echo "SKIP $name" > "$log"
    echo "0 0" > "$rcfile"
    return 0
    ;;
  esac

  local src="$progs/$name.mk"
  [ -e "$src" ] || src="$progs/$name"
  local built=""
  local cname="" profiles="" targets="" args="" files="" stdin="" stdout="" stderr="" code=0 limit=30

  run_case() { # name profile args stdin stdout stderr exit timeout files
    local rname=$1 prof=$2 rargs=$3 rstdin=$4 out=$5 err=$6 rcode=$7 rlimit=$8 rfiles=$9
    local exe="$work/bin/$rname-$prof"
    local dir="$work/run/$rname-$prof-$cname"
    mkdir -p "$dir"
    for f in $rfiles; do cp -R "$progs/$f" "$dir/"; done
    cp "$exe" "$dir/prog"
    local input=/dev/null
    [ -n "$rstdin" ] && input="$progs/$rstdin"
    local got
    (cd "$dir" && eval "set -- $rargs" && perl -e 'alarm shift; exec @ARGV' "$((rlimit * 3))" ./prog "$@" < "$input" > out.txt 2> err.txt)
    got=$?
    local why=""
    [ "$got" = "$rcode" ] || why="exit $got, want $rcode"
    if [ -n "$out" ]; then
      cmp -s "$dir/out.txt" <(tr -d '\r' < "$progs/$out") || why="$why stdout differs"
    elif [ -s "$dir/out.txt" ]; then
      why="$why unexpected stdout"
    fi
    if [ -n "$err" ]; then
      cmp -s <(drop_bt "$dir/err.txt") <(tr -d '\r' < "$progs/$err" | drop_bt /dev/stdin) || why="$why stderr differs"
    fi
    if [ -z "$why" ]; then
      pass=$((pass + 1))
      echo "PASS $rname $prof $cname"
    else
      fail=$((fail + 1))
      echo "FAIL $rname $prof $cname: $why"
      if [ -n "$out" ]; then
        echo "--- stdout, want (-) and got (+):"
        diff <(tr -d '\r' < "$progs/$out") "$dir/out.txt" | head -c 3000
      fi
      echo "--- stderr:"
      head -c 2000 "$dir/err.txt"
    fi
  }

  emit() {
    [ -n "$cname" ] || return 0
    case " $targets " in *" x86_64-linux "*) ;; *) return 0 ;; esac
    for prof in $profiles; do
      case " $built " in
        *" $prof "*) ;;
        *)
          local flags=""
          [ "$prof" = release ] && flags=--release
          local blog="$work/results/$name-$prof-build.log"
          if ! "$mk" build $flags -o "$work/bin/$name-$prof" "$src" > "$blog" 2>&1; then
            fail=$((fail + 1))
            echo "FAIL $name $prof: build"
            head -c 3000 "$blog"
            built="$built $prof-failed"
            continue
          fi
          built="$built $prof"
          ;;
      esac
      case " $built " in *" $prof-failed "*) continue ;; esac
      run_case "$name" "$prof" "$args" "$stdin" "$stdout" "$stderr" "$code" "$limit" "$files"
    done
  }

  {
    while IFS= read -r line || [ -n "$line" ]; do
      line=${line%$'\r'}
      t=${line#"${line%%[![:space:]]*}"}
      case "$t" in ''|'#'*) continue ;; esac
      key=${t%% *}
      val=""
      [ "$key" != "$t" ] && val=${t#* }
      if [ "$key" = case ]; then
        emit
        cname=$val profiles="dev release" targets="x86_64-windows x86_64-linux" args="" files="" stdin="" stdout="" stderr="" code=0 limit=30
        continue
      fi
      case "$key" in
        profile) profiles=$val ;;
        target) targets=$val ;;
        args) args=$val ;;
        files) files=$val ;;
        stdin) stdin=$val ;;
        stdout) stdout=$val ;;
        stderr) stderr=$val ;;
        exit) code=$val ;;
        timeout) limit=$val ;;
      esac
    done < "$cases"
    emit
  } > "$log"
  echo "$pass $fail" > "$rcfile"
}

names=()
active=0
for cases in "$progs"/*.cases; do
  name=$(basename "$cases" .cases)
  names+=("$name")
  run_program_cases "$cases" "$name" &
  active=$((active + 1))
  if [ "$active" -ge "$jobs" ]; then
    if wait -n 2>/dev/null; then
      active=$((active - 1))
    else
      wait
      active=0
    fi
  fi
done
wait

pass=0
fail=0
for name in "${names[@]}"; do
  cat "$work/results/$name.log"
  read -r p f < "$work/results/$name.counts"
  pass=$((pass + p))
  fail=$((fail + f))
done
echo "pass $pass fail $fail"
[ "$fail" = 0 ]
