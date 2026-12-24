// The frontend mutation gate: mutate what this branch changed under src/.
//
// A mutant is judged when it touches a changed line. A block that is only partly
// changed is not: emptying a whole component says nothing about one of its lines.
// The diff starts at the merge base of HEAD and MUTATION_BASE (default origin/dev).
import { execFileSync, spawnSync } from 'node:child_process'
import { readFileSync, rmSync, writeFileSync } from 'node:fs'
import { matchesGlob, resolve } from 'node:path'
import { Instrumenter } from '@stryker-mutator/instrumenter'

const exclusions = [
  ...JSON.parse(readFileSync('source-exclusions.json', 'utf8')),
  { glob: 'src/**/*.test.{ts,tsx}', reason: 'tests are what judges the mutants' },
  { glob: 'src/**/*.d.ts', reason: 'declarations only' },
]
const config = JSON.parse(readFileSync('stryker.config.json', 'utf8'))
// Shared with the Go gate, whose script explains the cap.
const MAX_TIMED_OUT_PCT = Number(readFileSync('../scripts/mutation-max-timed-out-pct', 'utf8'))
const REPORT = 'reports/mutation/mutation-changed.json'
const RUN_CONFIG = 'stryker.changed.json'

// The caller's git settings must not decide which lines count as changed, nor a
// hook's GIT_DIR which repository is read.
const gitEnv = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' }
for (const name of ['GIT_DIR', 'GIT_WORK_TREE', 'GIT_INDEX_FILE', 'GIT_DIFF_OPTS', 'GIT_EXTERNAL_DIFF', 'GIT_CONFIG_PARAMETERS', 'GIT_CONFIG_COUNT']) delete gitEnv[name]
const git = (...args) => execFileSync('git', ['-c', 'core.quotePath=false', ...args], { encoding: 'utf8', env: gitEnv, maxBuffer: 1 << 27 })

// whyNotJudged says why a changed file has no lines to mutate, or nothing for source.
function whyNotJudged(file) {
  const exclusion = exclusions.find(({ glob }) => matchesGlob(file, glob))
  if (exclusion) return `excluded: ${exclusion.reason}`
  if (!/\.tsx?$/.test(file)) return 'not TypeScript'
}

// changedLines maps each changed source file to its [first, last] line ranges, as
// the working tree has them: that is what stryker reads. Every changed file left
// out of the map is named, so that none goes missing silently.
function changedLines(base) {
  const changed = new Map()
  const add = (file, first, count) => {
    if (count > 0 && !whyNotJudged(file)) changed.set(file, [...(changed.get(file) ?? []), [first, first + count - 1]])
  }
  const diffOf = (...format) => git('diff', ...format, '--no-ext-diff', '--no-color', '--no-renames', '--relative', base, '--', 'src')
  const diff = diffOf('-U0', '--inter-hunk-context=0', '--src-prefix=a/', '--dst-prefix=b/')
  const names = diffOf('--name-only').split('\n').filter(Boolean)
  let file
  for (const line of diff.split('\n')) {
    // git ends the line with a tab when the name has a space.
    if (line.startsWith('+++ ')) file = line.slice('+++ b/'.length).replace(/\t$/, '')
    const hunk = /^@@ -\S+ \+(\d+)(?:,(\d+))? @@/.exec(line)
    if (!hunk) continue
    const count = Number(hunk[2] ?? 1)
    if (count > 0 && !names.includes(file)) throw new Error(`cannot map the added lines of ${file} to a changed file`)
    add(file, Number(hunk[1]), count)
  }
  const untracked = git('ls-files', '--others', '--exclude-standard', '--', 'src').split('\n').filter(Boolean)
  for (const name of untracked) add(name, 1, readFileSync(name, 'utf8').replace(/\n$/, '').split('\n').length)
  const skipped = [...names, ...untracked]
    .filter((name) => !changed.has(name))
    .map((name) => `${name} (${whyNotJudged(name) ?? 'only deletions'})`)
  return { changed, skipped }
}

// judged reports whether a mutant at these 1-based lines is evidence about the change.
function judged(ranges, mutatorName, first, last) {
  if (mutatorName === 'BlockStatement') return ranges.some(([a, b]) => first >= a && last <= b)
  return ranges.some(([a, b]) => first <= b && last >= a)
}

const key = (file, mutatorName, start, end) => `${file}:${start.line}:${start.column}-${end.line}:${end.column} ${mutatorName}`

// expectedMutants asks stryker's own instrumenter which mutants the changed lines
// carry, before any test runs, with 1-based lines and columns as the report has them.
async function expectedMutants(changed) {
  const quiet = () => {}
  const off = () => false
  const logger = { trace: quiet, debug: quiet, info: quiet, warn: quiet, error: quiet, fatal: quiet, isTraceEnabled: off, isDebugEnabled: off, isInfoEnabled: off, isWarnEnabled: off }
  const files = [...changed.keys()].map((file) => ({ name: resolve(file), content: readFileSync(file, 'utf8'), mutate: true }))
  const { mutants } = await new Instrumenter(logger).instrument(files, { plugins: null, ignorers: [], excludedMutations: config.mutator.excludedMutations })
  const oneBased = ({ line, column }) => ({ line: line + 1, column: column + 1 })
  return mutants.flatMap((mutant) => {
    const file = [...changed.keys()].find((name) => resolve(name) === mutant.fileName)
    const start = oneBased(mutant.location.start)
    const end = oneBased(mutant.location.end)
    if (!judged(changed.get(file), mutant.mutatorName, start.line, end.line)) return []
    return [{ file, mutatorName: mutant.mutatorName, start, end, excluded: mutant.status === 'Ignored' ? mutant.statusReason : undefined }]
  })
}

function runStryker(expected) {
  // One range per mutant: stryker mutates only what lies wholly inside a range.
  const mutate = [...new Set(expected.map(({ file, start, end }) => `${file}:${start.line}:${start.column - 1}-${end.line}:${end.column - 1}`))]
  rmSync(REPORT, { force: true })
  writeFileSync(RUN_CONFIG, JSON.stringify({
    ...config, mutate, jsonReporter: { fileName: REPORT },
    // The score is judged below, over the changed lines' mutants only.
    thresholds: { ...config.thresholds, break: null },
  }))
  try {
    const run = spawnSync(process.env.STRYKER ?? 'node_modules/.bin/stryker', ['run', RUN_CONFIG], { stdio: 'inherit' })
    if (run.status !== 0) throw new Error(`stryker failed (${run.error?.message ?? `exit ${run.status}`})`)
    return JSON.parse(readFileSync(REPORT, 'utf8'))
  } finally {
    rmSync(RUN_CONFIG, { force: true })
  }
}

function notApplicable(why) {
  console.log(`frontend mutation gate NOT APPLICABLE: ${why}`)
}

async function main() {
  const base = git('merge-base', 'HEAD', process.env.MUTATION_BASE || 'origin/dev').trim()
  const { changed, skipped } = changedLines(base)
  for (const what of skipped) console.log(`not judged: ${what}`)
  if (changed.size === 0) return notApplicable(`no changed UI source lines to judge since ${base}`)
  for (const [file, ranges] of changed) console.log(`changed: ${file} ${ranges.map((r) => r.join('-')).join(' ')}`)

  const found = await expectedMutants(changed)
  for (const m of found.filter((m) => m.excluded)) console.log(`not judged (${m.excluded}): ${key(m.file, m.mutatorName, m.start, m.end)}`)
  // Excluded mutants are dropped here: stryker refuses a run over them alone when
  // no test reaches the file.
  const expected = found.filter((m) => !m.excluded)
  if (expected.length === 0) return notApplicable(`no mutable code on the changed lines since ${base}`)

  const report = runStryker(expected)
  const results = Map.groupBy(
    Object.entries(report.files).flatMap(([file, { mutants }]) =>
      mutants.map((m) => ({ ...m, where: key(file, m.mutatorName, m.location.start, m.location.end) }))),
    (m) => m.where)
  // Two mutants can share a place and a mutator, so count them.
  const wanted = Map.groupBy(expected, (m) => key(m.file, m.mutatorName, m.start, m.end))
  const missing = [...wanted].filter(([k, mutants]) => (results.get(k)?.length ?? 0) < mutants.length).map(([k]) => k)
  if (missing.length) throw new Error(`stryker's report lacks mutants of the changed lines, so the ranges went wrong:\n${missing.join('\n')}`)

  const mine = [...wanted.keys()].flatMap((k) => results.get(k))
  const of = (...statuses) => mine.filter((m) => statuses.includes(m.status))
  const detected = of('Killed', 'Timeout').length
  const undetected = of('Survived', 'NoCoverage')
  const tested = detected + undetected.length
  console.log(`changed-line mutants: killed=${of('Killed').length} timeout=${of('Timeout').length} survived=${of('Survived').length} ` +
    `no_coverage=${of('NoCoverage').length} ignored=${of('Ignored').length} other=${mine.length - tested - of('Ignored').length}`)
  for (const m of undetected) console.log(`${m.status}: ${m.where} -> ${m.replacement}`)
  for (const m of of('Ignored')) console.log(`not judged (${m.statusReason}): ${m.where}`)
  if (tested === 0) {
    // Ignored is stryker's own choice (ignoreStatic); anything else is a run that broke.
    if (of('Ignored').length === mine.length) return notApplicable(`stryker ignores all ${mine.length} changed-line mutants`)
    throw new Error(`none of the ${mine.length} changed-line mutants could be judged`)
  }

  // A mutant that hangs a test was detected, but a busy machine times out real
  // survivors too. Over the cap the run proves neither.
  const timedOut = of('Timeout').length
  if (timedOut > 1 && timedOut * 100 > MAX_TIMED_OUT_PCT * tested) {
    throw new Error(`undetermined: ${timedOut} of ${tested} mutants timed out, over the cap of ${MAX_TIMED_OUT_PCT}%; rerun on a quiet machine`)
  }
  const score = (100 * detected) / tested
  const minimum = config.thresholds.break
  if (score < minimum) throw new Error(`mutation score ${score.toFixed(2)} on the changed lines is below ${minimum}`)
  console.log(`frontend mutation gate passed: score ${score.toFixed(2)} on the changed lines (minimum ${minimum})`)
}

main().catch((error) => {
  console.error(`frontend mutation gate FAILED: ${error.message}`)
  process.exitCode = 1
})
