#!/usr/bin/env bash
# Proves the frontend mutation gate (ui/scripts/mutate-changed.mjs) picks up what
# changed and can fail. Runs on a throwaway copy of ui/; needs ui/node_modules.
set -euo pipefail

# A git hook exports GIT_DIR and friends. With them set, every git command in a
# temporary directory works on the repository being pushed instead.
unset $(git rev-parse --local-env-vars)

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
toy="$(mktemp -d)"
stub="$(mktemp -d)" # outside the toy repo, which each case wipes with git clean
trap 'rm -rf "$toy" "$stub"' EXIT
failed=0

page=src/pages/MQTTBridgeDetailPage.tsx
page_test=src/pages/MQTTBridgeDetailPage.test.tsx

# The working tree, untracked files too: a gate not yet committed is the one under test.
git -C "$repo_root" ls-files -z --cached --others --exclude-standard ui | (cd "$repo_root" && xargs -0 cp --parents -t "$toy")
mkdir "$toy/scripts"
cp "$repo_root/scripts/mutation-max-timed-out-pct" "$toy/scripts/"
ln -s "$repo_root/ui/node_modules" "$toy/ui/node_modules"
printf 'ui/node_modules\nui/reports/\nui/.stryker-tmp/\n' > "$toy/.gitignore"
# Code with an expression and a block over several lines, for the selection cases.
mkdir -p "$toy/ui/src/utils"
cat > "$toy/ui/src/utils/gateProbe.ts" <<'TS'
export const pick = (x: number) =>
  x > 0
    ? 'a'
    : 'b'

export function block(x: number) {
  const y = x + 1
  return y
}
TS
# Names git writes differently in a diff: a space, and a quote it has to escape.
echo 'export const spaced = 1 > 0' > "$toy/ui/src/utils/gate probe.ts"
echo 'export const quoted = 1 > 0' > "$toy/ui/src/utils/gate\"probe.ts"
git -C "$toy" init -q
git -C "$toy" add -A
git -C "$toy" -c user.name=t -c user.email=t@invalid commit -qm baseline
baseline="$(git -C "$toy" rev-parse HEAD)"
[[ -z "${SELFTEST_SETUP_ONLY:-}" ]] || exit 0

# stub_stryker <body>: stands in for stryker, for cases a real run cannot produce.
# It is called as `stryker run <config>`.
stub_stryker() {
  printf '#!/bin/sh\n%s\n' "$1" > "$stub/stryker"
  chmod +x "$stub/stryker"
  echo "$stub/stryker"
}

# case_ <name> <expected exit> <pattern that must appear> <edit command> [stryker] [base] [pattern that must not appear]
# The message is asserted too: an exit 1 alone cannot tell the refusal under test
# from a broken copy of the project.
case_() {
  local name="$1" want="$2" msg="$3" edit="$4" stryker="${5:-}" base="${6:-$baseline}" absent="${7:-}" got=0
  git -C "$toy" reset -q --hard "$baseline"
  git -C "$toy" clean -qfd
  (cd "$toy/ui" && eval "$edit")
  (cd "$toy/ui" && env ${HOOK_GIT_DIR:+GIT_DIR="$HOOK_GIT_DIR"} ${stryker:+STRYKER="$stryker"} MUTATION_BASE="$base" node scripts/mutate-changed.mjs) >"$stub/last.log" 2>&1 || got=$?
  if [[ "$got" == "$want" ]] && grep -qE -- "$msg" "$stub/last.log" && { [[ -z "$absent" ]] || ! grep -qE -- "$absent" "$stub/last.log"; }; then
    printf 'ok    %s -> exit %s\n' "$name" "$got"
  else
    printf 'FAIL  %s -> exit %s, want %s matching %q\n' "$name" "$got" "$want" "$msg"
    sed 's/^/        /' "$stub/last.log" | tail -25
    failed=$((failed + 1))
  fi
}

case_ 'a change of excluded mutants only is not applicable' 0 'NOT APPLICABLE: no mutable code' \
  "echo \"export const tone = 'amber'\" > src/utils/lit.ts" "$(stub_stryker 'exit 2')"
# decoy_repo: a scratch repository to stand for the one a hook points git at. Its
# state is what decoy_state prints.
decoy="$stub/decoy"
git init -q "$decoy"
mkdir "$decoy/ui"
echo '{}' > "$decoy/ui/package.json"
git -C "$decoy" add -A
git -C "$decoy" -c user.name=t -c user.email=t@invalid commit -qm decoy
decoy_state() { git -C "$decoy" rev-parse HEAD; git -C "$decoy" status --porcelain; }
decoy_before="$(decoy_state)"
# unchanged_ <name>
unchanged_() {
  if [[ "$(decoy_state)" == "$decoy_before" ]]; then
    printf 'ok    %s\n' "$1"
  else
    printf 'FAIL  %s: the other repository changed\n' "$1"
    failed=$((failed + 1))
  fi
}
GIT_DIR="$decoy/.git" SELFTEST_SETUP_ONLY=1 bash "$0"
unchanged_ 'this selftest started by a hook leaves the pushed repository alone'
HOOK_GIT_DIR="$decoy/.git" case_ 'the gate run by a hook diffs its own repository' 0 \
  'not judged: src/utils/gateProbe\.ts \(only deletions\)' "sed -i 1d src/utils/gateProbe.ts"
case_ 'a changed file with a space in its name is judged' 1 'changed: src/utils/gate probe\.ts 1-1' \
  "sed -i 's/1 > 0/2 > 1/' 'src/utils/gate probe.ts'" "$(stub_stryker 'exit 2')"
case_ 'a changed file that cannot be mapped fails' 1 'gate FAILED: cannot map' \
  "sed -i 's/1 > 0/2 > 1/' 'src/utils/gate\"probe.ts'"

print_config="$(stub_stryker 'cat "$2"; exit 3')"
case_ 'no change is not applicable' 0 'NOT APPLICABLE: no changed UI source' ':'
case_ 'a test-only change is not applicable' 0 'NOT APPLICABLE: no changed UI source' "echo '// x' >> $page_test"
case_ 'a deletion alone is named and not judged' 0 'not judged: src/utils/gateProbe\.ts \(only deletions\)' "sed -i 1d src/utils/gateProbe.ts"
case_ 'an excluded file is named with its reason' 0 'not judged: src/main\.tsx \(excluded: bootstrap' "echo '// x' >> src/main.tsx"
case_ 'a change with no mutable code is not applicable' 0 'NOT APPLICABLE: no mutable code' "echo 'export type Probe = number' >> src/utils/gateProbe.ts"
case_ 'an unknown base fails' 1 'gate FAILED' ':' '' no-such-ref
case_ 'an expression changed on a later line is judged from where it starts' 1 'gateProbe\.ts:1:[0-9]+-4:[0-9]+' \
  "sed -i \"s/: 'b'/: String(x)/\" src/utils/gateProbe.ts" "$print_config"
case_ 'a block changed in part is left out' 1 'gateProbe\.ts:7:' \
  "sed -i 's/x + 1/x + 2/' src/utils/gateProbe.ts" "$print_config" "$baseline" 'gateProbe\.ts:6:'
case_ 'an untracked file is picked up' 1 'changed: src/utils/fresh\.ts 1-1' \
  "echo 'export const fresh = (x: number) => x > 1' > src/utils/fresh.ts" "$print_config"
one_line="sed -i 's/x + 1/x + 2/' src/utils/gateProbe.ts"
case_ 'stryker failing fails' 1 'stryker failed' "$one_line" "$(stub_stryker 'exit 2')"
case_ 'a missing report fails' 1 'gate FAILED: ENOENT.*mutation-changed' "$one_line" "$(stub_stryker 'exit 0')"
case_ 'a report that lacks the changed mutants fails' 1 'lacks mutants of the changed lines' "$one_line" \
  "$(stub_stryker 'mkdir -p reports/mutation; echo "{\"files\":{}}" > reports/mutation/mutation-changed.json')"

# The timeout cap, on counts a real run cannot be made to produce: a stand-in that
# reports every mutant of the changed files killed, the first TIMEOUTS as timed out.
cat > "$stub/report.mjs" <<'JS'
#!/usr/bin/env node
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
const { Instrumenter } = await import(resolve('node_modules/@stryker-mutator/instrumenter/dist/src/index.js'))
const config = JSON.parse(readFileSync(process.argv[3], 'utf8'))
const files = [...new Set(config.mutate.map((range) => range.split(':')[0]))]
const quiet = () => {}, off = () => false
const logger = { trace: quiet, debug: quiet, info: quiet, warn: quiet, error: quiet, fatal: quiet, isTraceEnabled: off, isDebugEnabled: off, isInfoEnabled: off, isWarnEnabled: off }
const { mutants } = await new Instrumenter(logger).instrument(files.map((file) => ({ name: resolve(file), content: readFileSync(file, 'utf8'), mutate: true })), { plugins: null, ignorers: [], excludedMutations: config.mutator.excludedMutations })
const oneBased = ({ line, column }) => ({ line: line + 1, column: column + 1 })
const report = { files: Object.fromEntries(files.map((file) => [file, { mutants: [] }])) }
mutants.forEach((m, i) => report.files[files.find((file) => resolve(file) === m.fileName)].mutants.push({
  mutatorName: m.mutatorName, location: { start: oneBased(m.location.start), end: oneBased(m.location.end) },
  status: i < Number(process.env.TIMEOUTS ?? 0) ? 'Timeout' : (process.env.STATUS ?? 'Killed'),
}))
// DROP_TWINS keeps one of the mutants that share a place and a mutator.
if (process.env.DROP_TWINS) {
  for (const entry of Object.values(report.files)) {
    entry.mutants = [...new Map(entry.mutants.map((m) => [JSON.stringify([m.mutatorName, m.location]), m])).values()]
  }
}
mkdirSync('reports/mutation', { recursive: true })
writeFileSync(config.jsonReporter.fileName, JSON.stringify(report))
JS
chmod +x "$stub/report.mjs"
# sums <n>: a new file with n+2 mutants: n sums, their array and the block.
sums() {
  echo "printf 'export function sums(x: number) {\n  return [%s]\n}\n' \"\$(printf 'x + %s, ' \$(seq $1))\" > src/utils/sums.ts"
}
# timeouts_ <name> <expected exit> <pattern> <sums> <timeouts>
timeouts_() {
  TIMEOUTS="$5" case_ "$1" "$2" "$3" "$(sums "$4")" "$stub/report.mjs"
}
timeouts_ 'timeouts at the cap pass' 0 'timeout=2 .*' 18 2
timeouts_ 'timeouts over the cap are undetermined' 1 'undetermined: 3 of 20 mutants timed out' 18 3
timeouts_ 'one timeout on a small change passes' 0 'timeout=1 ' 1 1
timeouts_ 'two of three timed out are undetermined' 1 'undetermined: 2 of 3 mutants timed out' 1 2

STATUS=CompileError case_ 'a run that could judge no mutant fails' 1 'gate FAILED: none of the 4 changed-line mutants could be judged' \
  "$(sums 2)" "$stub/report.mjs"
# x > 0 carries two EqualityOperator mutants at one place.
twins="sed -i 's/x + 1/x > 0/' src/utils/gateProbe.ts"
case_ 'every twin mutant reported passes' 0 'gate passed' "$twins" "$stub/report.mjs"
DROP_TWINS=1 case_ 'a report with one of two twin mutants fails' 1 'lacks mutants of the changed lines' "$twins" "$stub/report.mjs"

# Real stryker from here: two functions added to the page, far apart, called by
# tests that check the answer or ignore it.
# Declarations, not arrows: a module-level arrow is built once at import, where
# stryker cannot switch its mutant per test.
probes="sed -i '0,/^function /s/^function /export function gateTop(x: number) { return x > 0 }\n\nfunction /' $page
printf '\nexport function gateEnd(x: number) { return x < 0 }\n' >> $page"
# probe_test <name> <body>
probe_test() {
  printf "\nimport { %s } from './MQTTBridgeDetailPage'\nit('%s', () => { %s })\n" "$1" "$1" "$2"
}
asserts() {
  probe_test "$1" "expect([$1(1), $1(0), $1(-1)]).toEqual([$2])"
}
top_ok="$(asserts gateTop 'true, false, false')"
end_ok="$(asserts gateEnd 'false, false, true')"
case_ 'changes to the page that the tests assert pass' 0 'gate passed: score 100\.00' \
  "$probes; printf '%s\n%s\n' \"\$top_ok\" \"\$end_ok\" >> $page_test"
top_blind="$(probe_test gateTop 'gateTop(1)')"
case_ 'a survivor in the page fails, in the first of two changes' 1 'Survived: src/pages/MQTTBridgeDetailPage\.tsx' \
  "$probes; printf '%s\n%s\n' \"\$top_blind\" \"\$end_ok\" >> $page_test"

if (( failed > 0 )); then
  printf '\n%d case(s) failed\n' "$failed"
  exit 1
fi
echo
echo "all frontend mutation-gate cases passed"
