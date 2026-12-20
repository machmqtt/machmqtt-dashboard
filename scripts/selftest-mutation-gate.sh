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
base_src='package p

func Base() int { return 0 }

func Gap(x int) int {
	y := x
	// Three unchanged lines: they keep the two edits the
	// shared-hunk case makes around them in one diff hunk
	// without making those edits adjacent.
	return y
}
'
printf '%s' "$base_src" > "$toy/internal/p/p.go"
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

# gremlins_prints <lines>: a stand-in for `go run ...gremlins` that prints a fixed
# report, for cases a real run cannot produce (an output without a label).
gremlins_prints() {
    printf '#!/bin/sh\nprintf "%%s\\n" %s\n' "$(printf "'%s' " "$@")" > "$stub/go"
  chmod +x "$stub/go"
}

# case <name> <expected exit> <message that must appear> <source appended> <test appended> [stub] [p.go rewritten to this first]
# The message is asserted too: an exit 1 alone cannot tell the refusal under test
# from the toy failing to build.
case_() {
  local name="$1" want="$2" msg="$3" src="$4" tst="$5" use_stub="${6:-}" rewrite="${7:-}" got
  git -C "$toy" reset -q --hard "$baseline"
  git -C "$toy" clean -qfd
  if [[ -n "$rewrite" ]]; then
    printf '%s' "$rewrite" > "$toy/internal/p/p.go"
  fi
  printf '%s' "$src" >> "$toy/internal/p/p.go"
  printf '%s' "$tst" >> "$toy/internal/p/p_test.go"
  got=0
  (cd "$toy" && GREMLINS_TIMEOUT_COEFFICIENT=100 GO="${use_stub:+$stub/go}" GREMLINS_DIFF="$baseline" bash scripts/test-mutation-go.sh) >"$toy/last.log" 2>&1 || got=$?
  if [[ "$got" == "$want" ]] && grep -qE -- "$msg" "$toy/last.log"; then
    printf 'ok    %s -> exit %s\n' "$name" "$got"
  else
    printf 'FAIL  %s -> exit %s, want %s with message matching %q\n' "$name" "$got" "$want" "$msg"
    sed 's/^/        /' "$toy/last.log" | tail -15
    failed=$((failed + 1))
  fi
}

# The control first: without it, the refusals below could all be the toy failing to build.
case_ 'tests that assert every branch pass' 0 'mutation counts: killed=[1-9].* timeout_coefficient=100' "$branch" "$asserting"
case_ 'tests that ignore the result are refused' 1 'mutants survived' "$branch" "$ignoring"
case_ 'a function no test reaches is refused' 1 'NOT COVERED by any test' "$branch"$'\nfunc Unreached(x int) int {\n\tif x > 0 {\n\t\treturn 1\n\t}\n\treturn 2\n}\n' "$asserting"
case_ 'a change with nothing to mutate is refused' 1 "printed no 'Killed' count" $'\nfunc Noop() {}\n' ''
# Changes that add struct fields or switch cases carry no operator gremlins can
# mutate, yet differ as code, so the gate cannot know that in advance (#453).
# Gremlins then prints counts of zero with every candidate line Skipped; that is
# "nothing applicable to mutate", not a run that tested nothing.
fields_src=$'\ntype Cfg struct {\n\tName string\n\tPort int\n}\n\nfunc Kind(k string) string {\n\tvar out string\n\tswitch k {\n\tcase "a":\n\t\tout = "A"\n\tcase "b":\n\t\tout = "B"\n\t}\n\treturn out\n}\n'
# Gremlins skips (rather than omits) the mutants it finds outside the diff, so the
# baseline needs one unchanged mutable operator for that report to appear.
plain_baseline="$baseline"
printf 'package p\n\nfunc Unchanged(x int) bool { return x > 0 }\n' > "$toy/internal/p/unchanged.go"
git -C "$toy" add -A
git -C "$toy" -c user.name=t -c user.email=t@invalid commit -qm 'baseline with an unchanged operator'
baseline="$(git -C "$toy" rev-parse HEAD)"
case_ 'a change that only adds fields and cases is not applicable' 0 'not applicable' "$fields_src" ''
# The same report but with a mutable function nothing tests: skipped > 0 as above,
# yet not_covered > 0, which is untested code and must still be refused.
case_ 'mutable code no test reaches is refused despite skipped candidates' 1 '\(2 were reported NOT COVERED\)' $'\nfunc Untested(x int) bool {\n\treturn x < 3\n}\n' ''
baseline="$plain_baseline"
# Gremlins maps a diff hunk to one range as long as its added-line count. Two
# edits around the spacer share one default-context hunk, so without zero context
# it mutates only the first (its mutant killed) and never reaches the second,
# whose boundary mutant no test can kill: a false green. Gap's baseline has no
# mutable token, or the nothing-to-mutate case above would find some.
gap_src="${base_src/$'\ty := x\n'/$'\ty := x * 2\n'}"
gap_src="${gap_src/$'without making those edits adjacent.\n'/$'without making those edits adjacent.\n\tif y > 100 {\n\t\ty = 100\n\t}\n'}"
gap_test=$'\nfunc TestGap(t *testing.T) {\n\tif Gap(10) != 20 {\n\t\tt.Fatal("gap")\n\t}\n}\n'
case_ 'a survivor later in a shared diff hunk is refused' 1 'mutants survived' '' "$gap_test" '' "$gap_src"
# The same, with the caller's git environment trying to re-merge the hunks.
# GIT_DIFF_OPTS and command-scope config each beat the gate's repo-local
# settings; the global file does not today, and is here so it never starts to.
printf '[diff]\n\tinterHunkContext = 5\n' > "$stub/gitconfig"
GIT_CONFIG_GLOBAL="$stub/gitconfig" GIT_DIFF_OPTS=-u3 \
  GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=diff.interHunkContext GIT_CONFIG_VALUE_0=5 \
  case_ 'a survivor in a shared hunk is refused despite a hostile git environment' 1 'mutants survived' '' "$gap_test" '' "$gap_src"
# Everything that depends on timing runs on fixed counts from a stand-in for
# gremlins, so a busy box cannot change the verdict; the real-gremlins cases above
# have outcomes no timeout can alter, and run with a wide timeout coefficient.
# The arithmetic itself, on counts a real run cannot be made to produce exactly.
# 8 killed + 1 timed out + 1 survivor is on the 90% line only if the timeout is
# counted as detected (counted as a survivor it is 8 of 10): the bug where a
# correct test on an ordinary loop fails because i++ became i--.
gremlins_prints 'Killed: 8, Lived: 1, Not covered: 0' 'Timed out: 1, Not viable: 0, Skipped: 0'
case_ 'a timeout counts as detected: 8 killed, 1 survivor, 1 timed out passes' 0 'killed=8 lived=1 timed_out=1' "$branch" "$asserting" stub
# A small diff with one loop: its i++ mutant is the only timeout, 1 of 3 is 33%,
# and a fully asserting test must still pass.
gremlins_prints 'Killed: 2, Lived: 0, Not covered: 0' 'Timed out: 1, Not viable: 0, Skipped: 0'
case_ 'one timeout on a three-mutant diff passes' 0 'killed=2 lived=0 timed_out=1' "$branch" "$asserting" stub
gremlins_prints 'Killed: 7, Lived: 1, Not covered: 0' 'Timed out: 2, Not viable: 0, Skipped: 0'
case_ 'two timeouts in ten is over the cap' 1 'more than the cap allows' "$branch" "$asserting" stub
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
