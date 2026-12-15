#!/usr/bin/env bash
# Drives scripts/test-mutation-go.sh against a toy module so the gate is proven
# able to fail. Gremlins v0.6.0 once reported every mutant killed and exited 0
# at any score (#388); a release bump that regresses either behaviour must turn
# this red instead of quietly bringing back "mutation green" for any tests.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
toy="$(mktemp -d)"
stub="$(mktemp -d)" # outside the toy repo, which each case wipes with git clean
trap 'rm -rf "$toy" "$stub"' EXIT
failed=0

mkdir -p "$toy/scripts" "$toy/internal/p"
cp "$repo_root/scripts/test-mutation-go.sh" "$toy/scripts/"
echo internal > "$toy/scripts/mutation-go-paths"
printf 'module toy\n\ngo 1.24\n' > "$toy/go.mod"
: > "$toy/go.sum"
printf 'package p\n\nfunc Base() int { return 0 }\n' > "$toy/internal/p/p.go"
printf 'package p\n\nimport "testing"\n\nfunc TestBase(t *testing.T) { _ = Base() }\n' > "$toy/internal/p/p_test.go"
git -C "$toy" init -q
git -C "$toy" add -A
git -C "$toy" -c user.name=t -c user.email=t@invalid commit -qm baseline
baseline="$(git -C "$toy" rev-parse HEAD)"

branch='
func Branch(x int) int {
	if x > 0 {
		return 1
	}
	return 2
}
'
asserting='
func TestBranch(t *testing.T) {
	if Branch(5) != 1 || Branch(0) != 2 || Branch(-1) != 2 || Branch(1) != 1 {
		t.Fatal("branch")
	}
}
'
ignoring='
func TestBranch(t *testing.T) { _ = Branch(5) }
'

# An ordinary loop: i++ becoming i-- hangs the tests, which is a detected mutant.
loop='
func Sum(n int) int {
	s := 0
	for i := 0; i < n; i++ {
		s += i
	}
	return s
}
'
loop_test='
func TestSum(t *testing.T) {
	if Sum(4) != 6 || Sum(0) != 0 || Sum(1) != 0 || Sum(5) != 10 {
		t.Fatal("sum")
	}
}
'
# Enough asserted branches that the loop's few timed-out mutants stay under the cap
# even when a busy box times a stray one out too.
many_branches=$(for n in 1 2 3 4 5 6 7 8 9 10 11 12; do printf '%s' "${branch//Branch/Branch$n}"; done)
many_asserts=$(for n in 1 2 3 4 5 6 7 8 9 10 11 12; do printf '%s' "${asserting//Branch/Branch$n}"; done)

# gremlins_prints <lines>: a stand-in for `go run ...gremlins` that prints a fixed
# report, for cases a real run cannot produce (an output without a label).
gremlins_prints() {
    printf '#!/bin/sh\nprintf "%%s\\n" %s\n' "$(printf "'%s' " "$@")" > "$stub/go"
  chmod +x "$stub/go"
}

# case <name> <expected exit> <message that must appear> <source appended> <test appended> [stub]
# The message is asserted too: an exit 1 alone cannot tell the refusal under test
# from the toy failing to build.
case_() {
  local name="$1" want="$2" msg="$3" src="$4" tst="$5" use_stub="${6:-}" got
  git -C "$toy" reset -q --hard "$baseline"
  git -C "$toy" clean -qfd
  printf '%s' "$src" >> "$toy/internal/p/p.go"
  printf '%s' "$tst" >> "$toy/internal/p/p_test.go"
  got=0
  (cd "$toy" && GO="${use_stub:+$stub/go}" GREMLINS_DIFF="$baseline" bash scripts/test-mutation-go.sh) >"$toy/last.log" 2>&1 || got=$?
  if [[ "$got" == "$want" ]] && grep -qE -- "$msg" "$toy/last.log"; then
    printf 'ok    %s -> exit %s\n' "$name" "$got"
  else
    printf 'FAIL  %s -> exit %s, want %s with message matching %q\n' "$name" "$got" "$want" "$msg"
    sed 's/^/        /' "$toy/last.log" | tail -15
    failed=$((failed + 1))
  fi
}

# The control first: without it, the refusals below could all be the toy failing to build.
case_ 'tests that assert every branch pass' 0 'mutation counts: killed=[1-9]' "$branch" "$asserting"
case_ 'an ordinary loop that times out passes under the cap' 0 'timed_out=[1-9]' "$many_branches$loop" "$many_asserts$loop_test"
case_ 'timed-out mutants over the cap are refused' 1 'TIMED OUT' "$loop" "$loop_test"
case_ 'tests that ignore the result are refused' 1 'mutants survived' "$branch" "$ignoring"
case_ 'a function no test reaches is refused' 1 'NOT COVERED by any test' "$branch"$'\nfunc Unreached(x int) int {\n\tif x > 0 {\n\t\treturn 1\n\t}\n\treturn 2\n}\n' "$asserting"
case_ 'a change with nothing to mutate is refused' 1 "printed no 'Killed' count" $'\nfunc Noop() {}\n' ''
# The arithmetic itself, on counts a real run cannot be made to produce exactly.
# 8 killed + 1 timed out + 1 survivor is on the 90% line only if the timeout is
# counted as detected (counted as a survivor it is 8 of 10): the bug where a
# correct test on an ordinary loop fails because i++ became i--.
gremlins_prints 'Killed: 8, Lived: 1, Not covered: 0' 'Timed out: 1, Not viable: 0, Skipped: 0'
case_ 'a timeout counts as detected: 8 killed, 1 survivor, 1 timed out passes' 0 'killed=8 lived=1 timed_out=1' "$branch" "$asserting" stub
gremlins_prints 'Killed: 7, Lived: 1, Not covered: 0' 'Timed out: 2, Not viable: 0, Skipped: 0'
case_ 'two timeouts in ten is over the cap' 1 'TIMED OUT' "$branch" "$asserting" stub
gremlins_prints 'Killed: 0, Lived: 0, Not covered: 0' 'Timed out: 0, Not viable: 0, Skipped: 0'
case_ 'a run that tested zero mutants is refused' 1 'ran no mutants' "$branch" "$asserting" stub
gremlins_prints 'Killed: 3, Lived: 0, Not covered: 0'
case_ 'output missing a label is refused' 1 "printed no 'Timed out' count" "$branch" "$asserting" stub

if (( failed > 0 )); then
  printf '\n%d case(s) failed\n' "$failed"
  exit 1
fi
echo
echo "all mutation-gate cases passed"
