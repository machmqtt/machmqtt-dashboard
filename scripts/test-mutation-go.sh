#!/usr/bin/env bash
set -euo pipefail

# A git hook exports GIT_DIR and friends. With them set, every git command in a
# temporary directory works on the repository being pushed instead.
unset $(git rev-parse --local-env-vars)

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Gremlins only mutates lines that differ from the baseline. Defaulting to HEAD
# makes a clean checkout produce an empty diff, so the run would mutate nothing
# and report success without testing anything. Default instead to the merge base
# with the integration branch, which is the set of lines this branch introduces.
base_branch="${GREMLINS_BASE_BRANCH:-origin/dev}"
if [[ -n "${GREMLINS_DIFF:-}" ]]; then
  baseline_ref="$GREMLINS_DIFF"
elif baseline_ref="$(git -C "$repo_root" merge-base HEAD "$base_branch" 2>/dev/null)" && [[ -n "$baseline_ref" ]]; then
  :
else
  echo "error: cannot resolve a mutation baseline. Set GREMLINS_DIFF to a ref, or" >&2
  echo "       fetch $base_branch so a merge base can be computed." >&2
  exit 1
fi
go_command="${GO:-go}"
work_dir="$(mktemp -d)"
report_dir="$repo_root/mutation-reports"

cleanup() {
  rm -rf "$work_dir"
}
trap cleanup EXIT

# Gremlins clones its input once per worker. Constructing a Go-only module
# avoids copying .git, node_modules, browser artifacts, and mutation sandboxes.
# The directories come from scripts/mutation-go-paths, which scripts/verify.sh and
# CI also hand to mutable-go-diff: a path mutated here but not asked about there
# (or the reverse) is how a gate runs with nothing to mutate.
read -ra mutated_dirs < "$repo_root/scripts/mutation-go-paths"
git -C "$repo_root" archive "$baseline_ref" -- go.mod go.sum "${mutated_dirs[@]}" | tar -x -C "$work_dir"
git -C "$work_dir" init -q
# Gremlins v0.6.0 (internal/diff newChanges) maps each hunk of `git diff` to ONE
# range of LinesAdded lines starting at its first added line, i.e. it assumes a
# hunk's added lines are contiguous. Any context lets edits a few lines apart
# share a hunk, and every changed line past that range is silently never
# mutated. So the diff gremlins reads must have no context and no merged hunks.
# These repo-local settings say so; the gremlins subshell below also shuts out
# the caller's git environment, which could otherwise override or re-merge them.
git -C "$work_dir" config diff.context 0
git -C "$work_dir" config diff.interHunkContext 0
git -C "$work_dir" add .
git -C "$work_dir" -c user.name=mutation-test -c user.email=mutation@test.invalid commit -qm baseline

rsync -a "$repo_root/go.mod" "$repo_root/go.sum" "$work_dir/"
for dir in "${mutated_dirs[@]}"; do
  rsync -a --delete "$repo_root/$dir/" "$work_dir/$dir/"
done
git -C "$work_dir" add -N .

# An empty diff means gremlins would mutate nothing and exit 0. That is a
# vacuous pass, not a passing mutation score — refuse it. Scope the check the way
# gremlins actually works: it mutates non-test Go source only, so embedded
# assets, testdata, example config and *_test.go files all satisfy a bare
# `git diff` while leaving it with nothing to mutate.
if git -C "$work_dir" diff --quiet HEAD -- '*.go' ':(exclude)*_test.go'; then
  echo "error: no Go source changes against baseline $baseline_ref; nothing to mutate." >&2
  echo "       Refusing to report success for a mutation run that tested nothing." >&2
  exit 1
fi

mkdir -p "$report_dir"
# A report left by an earlier run must not be read as this one's.
rm -f "$report_dir/gremlins.json"
mutation_log="$work_dir/gremlins.out"
(
  cd "$work_dir"
  # Gremlins runs `git diff` itself, inheriting this environment. GIT_DIFF_OPTS
  # (-u3) and command-scope config (GIT_CONFIG_COUNT/GIT_CONFIG_PARAMETERS, what
  # `git -c` passes down) both override the repo-local settings and bring merged
  # hunks back; an external diff driver changes the format gremlins parses.
  # Global and system config lose to repo-local today, but are shut out too so
  # the diff does not hang on git's precedence rules.
  export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
  unset GIT_DIFF_OPTS GIT_EXTERNAL_DIFF GIT_CONFIG_PARAMETERS GIT_CONFIG_COUNT

  # GOMAXPROCS bounds each mutant's test run. Gremlins' own --test-cpu is not
  # used: v0.6.0 passes it to `go test` as the single argument "-cpu 2", which
  # go rejects with exit 1, and exit 1 is how gremlins recognises a KILLED
  # mutant. Every mutant was therefore reported killed, whatever the tests
  # asserted, and this gate reported 100% efficacy for a test that asserts nothing.
  # GREMLINS_TIMEOUT_COEFFICIENT widens how long a mutant's tests may run before
  # they count as timed out. Unset keeps gremlins' own default; a selftest raises
  # it so a busy box cannot turn an ordinary mutant into a timeout.
  GOMAXPROCS=2 "$go_command" run github.com/go-gremlins/gremlins/cmd/gremlins@v0.6.0 unleash \
    --diff HEAD \
    --output "$report_dir/gremlins.json" \
    --output-statuses lc \
    --workers 8 \
    ${GREMLINS_TIMEOUT_COEFFICIENT:+--timeout-coefficient "$GREMLINS_TIMEOUT_COEFFICIENT"}
) 2>&1 | tee "$mutation_log"

# Gremlins v0.6.0 never fails on its own --threshold-* flags: a run with every
# mutant LIVED ("Test efficacy: 0.00%") exits 0, so the thresholds are enforced
# here from the printed counts. A run that tested nothing is not a pass either:
# it exits 0 at 0% when no test reaches the mutants (NOT COVERED), or when it
# cannot attribute any to the diff (SKIPPED). Mutant coverage is the share of
# mutants a test reaches at all.
min_efficacy=90
min_mutant_coverage=95
max_timed_out_pct="$(<"$repo_root/scripts/mutation-max-timed-out-pct")" # shared with the frontend gate
# Read each count by its label, and refuse a log that lacks one: a gremlins
# release that renames a line must break this gate, not read as zero.
count() {
  local value
  value="$(grep -oE "$1: [0-9]+" "$mutation_log" | tail -n1 | grep -oE '[0-9]+$')" || true
  if [[ -z "$value" ]]; then
    echo "error: gremlins printed no '$1' count; its output format changed and this gate cannot judge the run" >&2
    exit 1
  fi
  echo "$value"
}
# skipped_on_added_lines prints "file:line" for each Skipped mutant in
# gremlins.json that lies on a line added by the diff gremlins was given.
skipped_on_added_lines() {
  local added
  added="$(git -C "$work_dir" -c diff.context=0 diff -U0 HEAD -- '*.go' ':(exclude)*_test.go' | awk '
    /^\+\+\+ b\// { file = substr($0, 7) }
    /^@@/ {
      split($3, range, ",")
      first = substr(range[1], 2) + 0
      count = (range[2] == "") ? 1 : range[2] + 0
      for (i = 0; i < count; i++) print file ":" first + i
    }')"
  jq -r '.files[] | .file_name as $f | .mutations[] | select(.status == "SKIPPED") | "\($f):\(.line)"' \
    "$report_dir/gremlins.json" | grep -Fxf <(printf '%s\n' "$added") || true
}

killed=$(count Killed); lived=$(count Lived); uncovered=$(count 'Not covered'); timed_out=$(count 'Timed out'); skipped=$(count Skipped); not_viable=$(count 'Not viable')
tested=$((killed + lived + timed_out))
echo "mutation counts: killed=$killed lived=$lived timed_out=$timed_out not_covered=$uncovered skipped=$skipped not_viable=$not_viable tested=$tested${GREMLINS_TIMEOUT_COEFFICIENT:+ timeout_coefficient=$GREMLINS_TIMEOUT_COEFFICIENT}"
# A diff that only adds struct fields or switch cases (or only deletes lines)
# differs as code, so the empty-diff check above passes it, but carries no
# operator gremlins can mutate: every mutant it finds lies outside the diff and is
# reported Skipped, and none is tested (#453). That is "nothing applicable". The
# decision is read from gremlins' own report so the gate and the mutator cannot
# disagree. It must not hide a failure of gremlins' own diff mapping, so it also
# requires that no NOT COVERED or NOT VIABLE mutant exists and that no Skipped
# mutant (gremlins.json lists them whatever --output-statuses says) sits on a
# line the diff added.
if (( tested == 0 && uncovered == 0 && not_viable == 0 && skipped > 0 )); then
  on_changed_lines="$(skipped_on_added_lines)"
  if [[ -n "$on_changed_lines" ]]; then
    echo "error: gremlins skipped mutants on lines this change added, so its diff mapping failed:" >&2
    echo "$on_changed_lines" >&2
    exit 1
  fi
  echo "mutation gate not applicable: gremlins found no mutable operator on the changed lines ($skipped mutants outside the diff); nothing to test."
  exit 0
fi
if (( tested == 0 )); then
  echo "error: gremlins ran no mutants against baseline $baseline_ref" >&2
  echo "       ($uncovered were reported NOT COVERED). A 0% score is not a pass." >&2
  exit 1
fi
# A mutant that hangs the tests (i++ becoming i-- in a loop) was detected: the
# suite did not pass on it. Counting it as a survivor would fail a correct,
# fully asserting test on any ordinary loop. But a slow box can also time out
# real survivors, so timeouts are capped instead of trusted without limit: at
# 10% of tested, but never below one, since a small diff with a single loop would
# otherwise fail on its own i++ mutant (1 of 3 is 33%). The price is that one
# load-induced timeout on a tiny diff can hide one survivor.
if (( timed_out > 1 && timed_out * 100 > max_timed_out_pct * tested )); then
  echo "error: $timed_out of $tested mutants TIMED OUT: more than the cap allows (the larger of 1 and ${max_timed_out_pct}% of tested)." >&2
  exit 1
fi
if (( (killed + timed_out) * 100 < min_efficacy * tested )); then
  echo "error: $lived of $tested mutants survived: efficacy is below ${min_efficacy}%. A test must fail when its mutant is introduced." >&2
  exit 1
fi
if (( tested * 100 < min_mutant_coverage * (tested + uncovered) )); then
  echo "error: $uncovered of $((tested + uncovered)) mutants are NOT COVERED by any test: mutant coverage is below ${min_mutant_coverage}%." >&2
  exit 1
fi
