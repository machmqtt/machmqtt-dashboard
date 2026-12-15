#!/usr/bin/env bash
# Drives scripts/test-mutation-go.sh against a toy module so the gate is proven
# able to fail. Gremlins v0.6.0 once reported every mutant killed and exited 0
# at any score (#388); a release bump that regresses either behaviour must turn
# this red instead of quietly bringing back "mutation green" for any tests.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
toy="$(mktemp -d)"
trap 'rm -rf "$toy"' EXIT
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

# case <name> <expected exit> <source appended> <test appended>
case_() {
  local name="$1" want="$2" src="$3" tst="$4" got
  git -C "$toy" reset -q --hard "$baseline"
  git -C "$toy" clean -qfd
  printf '%s' "$src" >> "$toy/internal/p/p.go"
  printf '%s' "$tst" >> "$toy/internal/p/p_test.go"
  got=0
  (cd "$toy" && GREMLINS_DIFF="$baseline" bash scripts/test-mutation-go.sh) >"$toy/last.log" 2>&1 || got=$?
  if [[ "$got" == "$want" ]]; then
    printf 'ok    %s -> exit %s\n' "$name" "$got"
  else
    printf 'FAIL  %s -> exit %s, want %s\n' "$name" "$got" "$want"
    sed 's/^/        /' "$toy/last.log" | tail -15
    failed=$((failed + 1))
  fi
}

# The control first: without it, the refusals below could all be the toy failing to build.
case_ 'tests that assert every branch pass' 0 "$branch" "$asserting"
case_ 'tests that ignore the result are refused' 1 "$branch" "$ignoring"
case_ 'a function no test reaches is refused' 1 "$branch"$'\nfunc Unreached(x int) int {\n\tif x > 0 {\n\t\treturn 1\n\t}\n\treturn 2\n}\n' "$asserting"
case_ 'a change with nothing to mutate is refused' 1 $'\nfunc Noop() {}\n' ''

if (( failed > 0 )); then
  printf '\n%d case(s) failed\n' "$failed"
  exit 1
fi
echo
echo "all mutation-gate cases passed"
