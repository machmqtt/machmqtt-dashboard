#!/usr/bin/env bash
# Proves the frontend mutation gate (ui/scripts/mutate-changed.mjs) picks up what
# changed and can fail. Runs on a throwaway copy of ui/; needs ui/node_modules.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
toy="$(mktemp -d)"
stub="$(mktemp -d)" # outside the toy repo, which each case wipes with git clean
trap 'rm -rf "$toy" "$stub"' EXIT
failed=0

page=src/pages/MQTTBridgeDetailPage.tsx
page_test=src/pages/MQTTBridgeDetailPage.test.tsx

# The working tree, untracked files too: a gate not yet committed is the one under test.
git -C "$repo_root" ls-files -z --cached --others --exclude-standard ui | (cd "$repo_root" && xargs -0 cp --parents -t "$toy")
ln -s "$repo_root/ui/node_modules" "$toy/ui/node_modules"
printf 'ui/node_modules\nui/reports/\nui/.stryker-tmp/\n' > "$toy/.gitignore"
# Code with an expression and a block over several lines, for the selection cases.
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
git -C "$toy" init -q
git -C "$toy" add -A
git -C "$toy" -c user.name=t -c user.email=t@invalid commit -qm baseline
baseline="$(git -C "$toy" rev-parse HEAD)"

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
  (cd "$toy/ui" && env ${stryker:+STRYKER="$stryker"} MUTATION_BASE="$base" node scripts/mutate-changed.mjs) >"$stub/last.log" 2>&1 || got=$?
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
