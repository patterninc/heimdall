#!/usr/bin/env node
// Next.js writes route-bundle-stats.json only for Turbopack builds. Budgets: web/README.md, "Bundle-size budget".
import { existsSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'

const webDir = join(dirname(fileURLToPath(import.meta.url)), '..')
const budgetsFile = join(webDir, 'bundle-budgets.json')
const statsFile = join(webDir, '.next/diagnostics/route-bundle-stats.json')
const chunkRef = /static\/chunks\/[\w-]+\.js/g
const KB = 1024

if (!existsSync(statsFile)) {
  console.error(
    `bundle-size: ${statsFile} is missing. Run \`next build\` (Turbopack) first.`,
  )
  process.exit(1)
}

const { routes: budgets } = JSON.parse(readFileSync(budgetsFile, 'utf8'))
const stats = JSON.parse(readFileSync(statsFile, 'utf8'))

const sizes = new Map()
const sizeOf = (path) => {
  if (!sizes.has(path)) {
    const bytes = readFileSync(join(webDir, path))
    sizes.set(path, {
      raw: bytes.length,
      gzip: gzipSync(bytes, { level: 9 }).length,
      refs: (bytes.toString('utf8').match(chunkRef) ?? []).map(
        (ref) => `.next/${ref}`,
      ),
    })
  }
  return sizes.get(path)
}

// Next's first-load list leaves out chunks loaded through next/dynamic, which hold most of the list-page code.
const closure = (entry) => {
  const seen = new Set(entry)
  const queue = [...entry]
  while (queue.length > 0) {
    for (const ref of sizeOf(queue.pop()).refs) {
      if (!seen.has(ref) && existsSync(join(webDir, ref))) {
        seen.add(ref)
        queue.push(ref)
      }
    }
  }
  return [...seen]
}

const total = (paths) =>
  paths.reduce(
    (sum, path) => ({
      raw: sum.raw + sizeOf(path).raw,
      gzip: sum.gzip + sizeOf(path).gzip,
    }),
    { raw: 0, gzip: 0 },
  )

const kb = (bytes) => (bytes / KB).toFixed(1)
const rows = []
const failures = []

for (const [route, budget] of Object.entries(budgets)) {
  const stat = stats.find((row) => row.route === route)
  if (!stat) {
    failures.push(
      `${route}: not in the build output. Fix the route name in bundle-budgets.json.`,
    )
    continue
  }
  const firstLoad = total(stat.firstLoadChunkPaths).gzip
  const withModule = total(closure(stat.firstLoadChunkPaths)).gzip
  rows.push({
    route,
    'first load kB': kb(firstLoad),
    'first-load budget kB': budget.firstLoadGzipKb,
    'with page module kB': kb(withModule),
    'with-module budget kB': budget.totalGzipKb,
  })
  if (firstLoad > budget.firstLoadGzipKb * KB) {
    failures.push(
      `${route}: first-load JS is ${kb(firstLoad)} kB gzip, budget is ${budget.firstLoadGzipKb} kB.`,
    )
  }
  if (withModule > budget.totalGzipKb * KB) {
    failures.push(
      `${route}: JS with the page module is ${kb(withModule)} kB gzip, budget is ${budget.totalGzipKb} kB.`,
    )
  }
}

console.log('bundle-size: list-page JS budgets (gzip)')
console.table(rows)

if (failures.length > 0) {
  console.error(`bundle-size: over budget\n  ${failures.join('\n  ')}`)
  console.error(
    'Make the bundle smaller, or raise the budget in bundle-budgets.json with a reason in the PR (web/README.md).',
  )
  process.exit(1)
}
console.log('bundle-size: all list pages are within budget')
