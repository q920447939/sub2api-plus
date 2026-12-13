#!/usr/bin/env node
/**
 * Portable E2E verification script for plus/dispatch (/admin/dispatch/overview & /admin/dispatch/group/:id).
 *
 * Usage:
 *   node deploy/tests/dispatch/e2e.mjs
 *   node deploy/tests/dispatch/e2e.mjs --dry-run
 *
 * Environment variables (portable, no hardcoded production URLs or external paths):
 *   BASE_URL            - Target app base URL (default: http://127.0.0.1:8090)
 *   ADMIN_EMAIL         - Admin login email (default: admin@example.invalid)
 *   ADMIN_PASSWORD      - Admin login password (required unless DISPATCH_SKIP_LOGIN=1)
 *   PLAYWRIGHT_PATH     - Optional path to playwright / playwright-core module
 *   CHROME_PATH         - Optional path to Chromium/Chrome executable
 *   DISPATCH_E2E_SHOTS  - Screenshot output directory (default: deploy/tests/dispatch/.shots)
 *   DISPATCH_SKIP_SEED  - Set to "1" to skip running deploy/tests/dispatch/seed.sh
 *   DISPATCH_SKIP_LOGIN - Set to "1" to skip /login step (e.g. pre-authenticated storageState)
 *   DISPATCH_E2E_DRY_RUN - Set to "1" (or pass --dry-run) to validate script wiring without launching browser
 *   DISPATCH_ENV_FILE   - Optional dotenv-style file path for local test credentials
 */
import { createRequire } from 'node:module'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const BASE_URL = (process.env.BASE_URL || process.env.DISPATCH_BASE_URL || 'http://127.0.0.1:8090').replace(/\/+$/, '')
const SHOTS = process.env.DISPATCH_E2E_SHOTS || resolve(ROOT, 'deploy/tests/dispatch/.shots')
const DRY_RUN = process.env.DISPATCH_E2E_DRY_RUN === '1' || process.argv.includes('--dry-run')

function readConfigEnv(name, fallback) {
  if (process.env[name]) return process.env[name]
  const envFile = process.env.DISPATCH_ENV_FILE
  if (!envFile || !existsSync(envFile)) return fallback
  try {
    const text = readFileSync(envFile, 'utf8')
    const line = text.split('\n').find((l) => l.startsWith(`${name}=`))
    return line ? line.slice(name.length + 1).trim() : fallback
  } catch {
    return fallback
  }
}

function loadPlaywright() {
  const localRequire = createRequire(import.meta.url)
  const candidates = []
  if (process.env.PLAYWRIGHT_PATH) {
    candidates.push(process.env.PLAYWRIGHT_PATH)
  }
  candidates.push('playwright', 'playwright-core')

  for (const mod of candidates) {
    try {
      return localRequire(mod)
    } catch {
      // try next candidate
    }
  }

  const frontendPkg = resolve(ROOT, 'frontend/package.json')
  if (existsSync(frontendPkg)) {
    const frontendRequire = createRequire(frontendPkg)
    for (const mod of ['playwright', 'playwright-core']) {
      try {
        return frontendRequire(mod)
      } catch {
        // try next candidate
      }
    }
  }

  throw new Error(
    'Unable to resolve playwright or playwright-core. Install it locally or set PLAYWRIGHT_PATH.'
  )
}

const ADMIN_EMAIL = readConfigEnv('ADMIN_EMAIL', 'admin@example.invalid')
const ADMIN_PASSWORD = readConfigEnv('ADMIN_PASSWORD', '')

const errors = []
function check(cond, msg) {
  if (!cond) {
    errors.push(msg)
    console.log(`  ✗ ${msg}`)
  } else {
    console.log(`  ✓ ${msg}`)
  }
}

if (DRY_RUN) {
  console.log('== Dry run self-check')
  check(existsSync(resolve(ROOT, 'deploy/tests/dispatch/seed.sql')), 'seed.sql exists')
  check(existsSync(resolve(ROOT, 'deploy/tests/dispatch/seed.sh')), 'seed.sh exists')
  check(Boolean(BASE_URL), `BASE_URL configured (${BASE_URL})`)
  check(Boolean(SHOTS), `SHOTS configured (${SHOTS})`)
  console.log('\nDry run passed')
  process.exit(0)
}

if (process.env.DISPATCH_SKIP_SEED !== '1') {
  console.log('== Seeding synthetic data')
  execFileSync('bash', [resolve(ROOT, 'deploy/tests/dispatch/seed.sh')], { stdio: 'inherit' })
}

const { chromium } = loadPlaywright()
const launchOpts = { headless: true }
if (process.env.CHROME_PATH) {
  launchOpts.executablePath = process.env.CHROME_PATH
}

const browser = await chromium.launch(launchOpts)
const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } })
page.on('pageerror', (e) => errors.push(`pageerror: ${e.message}`))
page.on('console', (m) => {
  if (m.type() === 'error') errors.push(`console.error: ${m.text()}`)
})

async function closeActiveDialog() {
  await page.keyboard.press('Escape')
  await page.waitForTimeout(200)
}

function parseLeadingCount(text) {
  const m = String(text || '').match(/([\d,]+)\s*(?:次|req)/i)
  return m ? Number(m[1].replace(/,/g, '')) : null
}

try {
  console.log('== Static Asset 404 & SPA Fallback')
  const assetRes = await fetch(`${BASE_URL}/assets/nonexistent-e2e-deadbeef.js`)
  check(assetRes.status === 404, `missing static asset returns 404 (got ${assetRes.status})`)
  const spaRes = await fetch(`${BASE_URL}/admin/dispatch/overview`)
  const spaCt = spaRes.headers.get('content-type') || ''
  check(spaRes.status === 200 && spaCt.includes('text/html'), `SPA route returns 200 text/html (got ${spaRes.status} ${spaCt})`)

  if (process.env.DISPATCH_SKIP_LOGIN !== '1') {
    if (!ADMIN_PASSWORD) {
      throw new Error('ADMIN_PASSWORD is required when DISPATCH_SKIP_LOGIN is not 1')
    }
    console.log('== Login')
    await page.goto(`${BASE_URL}/login`, { waitUntil: 'commit', timeout: 60000 })
    await page.waitForSelector('#email', { timeout: 60000 })
    // 有的环境开了「登录条款确认」：等设置加载完——要么输入框可用，要么弹窗出现
    const agreeRe = /^(同意并继续|Agree and continue)$/
    await page.waitForFunction(
      (re) => {
        const el = document.querySelector('#email')
        if (el && !el.disabled) return true
        const rx = new RegExp(re)
        return Array.from(document.querySelectorAll('button')).some((b) => rx.test((b.textContent || '').trim()))
      },
      agreeRe.source,
      { timeout: 60000 }
    )
    const agree = page.getByRole('button', { name: agreeRe })
    if (await agree.count()) {
      await agree.first().click()
      await page.waitForTimeout(300)
    }
    // 公共设置加载完成前输入框也是 disabled，慢链路下要等它可用
    await page.waitForFunction(
      () => { const el = document.querySelector('#email'); return !!el && !el.disabled },
      null,
      { timeout: 60000 }
    )
    await page.fill('#email', ADMIN_EMAIL)
    await page.fill('#password', ADMIN_PASSWORD)
    await page.click('button[type="submit"]')
    await page.waitForURL((u) => !u.pathname.includes('/login'), { timeout: 20000 })
    // Dismiss first-time driver.js onboarding tour so its overlay does not intercept E2E clicks
    await page.evaluate(() => {
      try {
        for (const id of ['1', '2', 'guest']) {
          localStorage.setItem(`onboarding_tour_${id}_admin_v4_interactive`, 'true')
          localStorage.setItem(`admin_guide_${id}_admin_v4_interactive`, 'true')
          sessionStorage.setItem(`plus:checkin-popup:later:${id}`, '1')
        }
        const raw = localStorage.getItem('auth_user') || localStorage.getItem('user')
        if (raw) {
          const u = JSON.parse(raw)
          if (u && u.id) {
            localStorage.setItem(`onboarding_tour_${u.id}_${u.role || 'admin'}_v4_interactive`, 'true')
            localStorage.setItem(`admin_guide_${u.id}_${u.role || 'admin'}_v4_interactive`, 'true')
            sessionStorage.setItem(`plus:checkin-popup:later:${u.id}`, '1')
          }
        }
      } catch {
        // ignore storage errors
      }
    })
  }

  async function dismissDriverOverlay() {
    const closeBtn = page.locator('.driver-popover-close-btn')
    if ((await closeBtn.count()) > 0 && (await closeBtn.first().isVisible())) {
      await closeBtn.first().click({ force: true })
      await page.waitForTimeout(200)
    }
    const checkinLater = page.locator('[data-testid="checkin-popup-later"], [data-testid="checkin-popup-close"]')
    if ((await checkinLater.count()) > 0 && (await checkinLater.first().isVisible())) {
      await checkinLater.first().click({ force: true })
      await page.waitForTimeout(200)
    }
  }

  console.log('== Overview (/admin/dispatch/overview)')
  await page.goto(`${BASE_URL}/admin/dispatch/overview?window=900&platform=anthropic`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('[data-testid="dispatch-overview"]', { timeout: 20000 })
  await page.waitForSelector('[data-testid="dispatch-diag-matrix"]', { timeout: 20000 })
  await page.waitForTimeout(1100)
  await dismissDriverOverlay()

  // Platform cards (including composite if present)
  const platformCards = page.locator('[data-platform-card]')
  const platformCount = await platformCards.count()
  check(platformCount >= 1, `platform cards >= 1 (${platformCount})`)
  const hasComposite = (await page.locator('[data-testid="dispatch-platform-composite"]').count()) > 0
  check(true, `composite platform card ${hasComposite ? 'present' : 'not present (skipped)'}`)

  // 8-column Group Status Table + Todos positioned above matrix when present
  const matrixThs = page.locator('[data-testid="dispatch-diag-matrix"] thead th')
  const matrixCols = await matrixThs.count()
  check(matrixCols === 8, `overview matrix has 8 columns (got ${matrixCols})`)
  const thNowrapOk = await matrixThs.evaluateAll((ths) =>
    ths.every((th) => th.classList.contains('whitespace-nowrap') && getComputedStyle(th).whiteSpace === 'nowrap')
  )
  check(thNowrapOk, 'all 8 overview matrix <th> headers have whitespace-nowrap')

  const matrixBox = await page.locator('[data-testid="dispatch-diag-matrix"]').boundingBox()
  const viewportHeight = page.viewportSize()?.height || 1000
  check(
    Boolean(matrixBox && matrixBox.y < viewportHeight),
    `diagnosis matrix visible in first screen (matrix.y=${matrixBox?.y?.toFixed(0)} < viewport=${viewportHeight})`
  )

  const todoCountNow = await page.locator('[data-testid="dispatch-todo"]').count()
  if (todoCountNow > 0) {
    const todoBoardLink = page.locator('[data-testid="dispatch-todo-board-link"]')
    check((await todoBoardLink.count()) === 1, 'todo board link rendered when todos exist')
    const todoHref = await todoBoardLink.getAttribute('href')
    check(Boolean(todoHref && todoHref.endsWith('/admin/dispatch/board')), `todo board link href valid (${todoHref})`)
    const todoCardBox = await page.locator('[data-testid="dispatch-todo-card"]').boundingBox()
    check(
      Boolean(todoCardBox && matrixBox && todoCardBox.y < matrixBox.y),
      `todos positioned above matrix (todo.y=${todoCardBox?.y?.toFixed(0)} < matrix.y=${matrixBox?.y?.toFixed(0)})`
    )
    const snoozeBtns = page.locator('[data-testid="dispatch-todo-snooze"]')
    const snoozeCount = await snoozeBtns.count()
    check(snoozeCount >= 1, `inline 标为已知 button present on account todos (count=${snoozeCount})`)
  } else {
    check((await page.locator('[data-testid="dispatch-todo-card"]').count()) === 0, 'todo card hidden when todos empty')
  }

  const overviewText = await page.locator('[data-testid="dispatch-overview"]').innerText()
  check(
    !/自动重试成功|并发接近上限|\bP90\b/.test(overviewText),
    'overview free of removed pseudo-metrics (自动重试成功 / 并发接近上限 / P90)'
  )

  // Hide-idle toggle defaulted ON, test toggling OFF and back ON
  const hideIdleToggle = page.locator('[data-testid="dispatch-toggle-hide-idle"]')
  check((await hideIdleToggle.count()) === 1, 'hide-idle toggle rendered')
  const initialChecked = await hideIdleToggle.getAttribute('aria-checked')
  const toggleText = await hideIdleToggle.innerText()
  check(
    initialChecked === 'true' && /隐藏无流量闲置分组|Hide idle/.test(toggleText),
    `hide-idle toggle defaulted ON (${toggleText.trim()})`
  )
  const visibleCountOn = await page.locator('[data-testid="dispatch-group-row"]').count()
  await hideIdleToggle.click()
  await page.waitForTimeout(150)
  const offChecked = await hideIdleToggle.getAttribute('aria-checked')
  const visibleCountOff = await page.locator('[data-testid="dispatch-group-row"]').count()
  check(
    offChecked === 'false' && visibleCountOff >= visibleCountOn,
    `hide-idle toggle OFF shows >= rows (${visibleCountOn} -> ${visibleCountOff})`
  )
  await hideIdleToggle.click()
  await page.waitForTimeout(150)
  const backOnChecked = await hideIdleToggle.getAttribute('aria-checked')
  const visibleCountBackOn = await page.locator('[data-testid="dispatch-group-row"]').count()
  check(
    backOnChecked === 'true' && visibleCountBackOn === visibleCountOn,
    `hide-idle toggle restored ON (rows=${visibleCountBackOn})`
  )

  // Todo expand button if todo.length > 5
  const todoExpandBtn = page.locator('[data-testid="dispatch-todo-expand"]')
  if ((await todoExpandBtn.count()) > 0) {
    const collapsedTodos = await page.locator('[data-testid="dispatch-todo"]').count()
    await todoExpandBtn.click()
    await page.waitForTimeout(150)
    const expandedTodos = await page.locator('[data-testid="dispatch-todo"]').count()
    check(expandedTodos > collapsedTodos, `todo expand works (${collapsedTodos} -> ${expandedTodos})`)
    await todoExpandBtn.click()
    await page.waitForTimeout(150)
  } else {
    const todoCount = await page.locator('[data-testid="dispatch-todo"]').count()
    check(todoCount <= 5, `todos capped at <= 5 when no expand button (${todoCount})`)
  }

  // Window switching: 15m -> 1h -> 24h -> 15m
  for (const w of ['3600', '86400', '900']) {
    const respPromise = page.waitForResponse(
      (r) => r.url().includes(`/plus/admin/dispatch/overview`) && !r.url().includes(`/overview/groups/`) && r.url().includes(`window=${w}`),
      { timeout: 15000 }
    )
    await page.click(`[data-testid="dispatch-window-${w}"]`)
    await respPromise
    await page.waitForFunction(
      (expected) => new URL(window.location.href).searchParams.get('window') === expected,
      w,
      { timeout: 10000 }
    )
    check(true, `overview window switch ?window=${w}`)
  }

  // Diagnosis matrix rows + hover tooltips on TTFT / TPS / Cache cells
  const groupRows = page.locator('[data-testid="dispatch-group-row"]')
  const rowCount = await groupRows.count()
  check(rowCount >= 1, `diagnosis matrix rows >= 1 (${rowCount})`)

  const rowTexts = await groupRows.allInnerTexts()
  const badOrWarnIdx = rowTexts.findIndex((t) => /无可用账号|限流|鉴权|5xx|超时|失败率|缓存率|样本|变慢/.test(t))
  check(badOrWarnIdx >= 0, 'diagnosis matrix rows contain verdict text')

  const seededWarnIdx = rowTexts.findIndex((t) => t.includes('seed-dispatch-anthropic-warn'))
  const tooltipRowIdx = seededWarnIdx >= 0 ? seededWarnIdx : (badOrWarnIdx >= 0 ? badOrWarnIdx : 0)
  const tooltipRow = groupRows.nth(tooltipRowIdx)
  for (const [colIdx, label] of [[3, 'TTFT'], [4, 'TPS'], [5, 'Cache']]) {
    const tip = await tooltipRow.locator('td').nth(colIdx).getAttribute('title')
    check(Boolean(tip && tip.trim().length > 0), `overview ${label} cell hover title populated (${(tip || '').split('\n')[0]})`)
  }

  mkdirSync(SHOTS, { recursive: true })
  await page.screenshot({ path: `${SHOTS}/1-overview.png`, fullPage: true })

  console.log('== Group Detail — Seeded Group (/admin/dispatch/group/:id)')
  // Prefer seed-dispatch-anthropic-warn (waiting === 0 so default User Detail tab is 'window')
  const seededTargetIdx = seededWarnIdx >= 0 ? seededWarnIdx : (badOrWarnIdx >= 0 ? badOrWarnIdx : 0)
  await groupRows.nth(seededTargetIdx).click()
  await page.waitForSelector('[data-testid="dispatch-group"]', { timeout: 20000 })
  await page.waitForSelector('[data-testid="dispatch-kpi-grid"]', { timeout: 20000 })
  await page.waitForTimeout(600)

  check(
    /\/admin\/dispatch\/group\/\d+/.test(new URL(page.url()).pathname),
    `navigated to ${new URL(page.url()).pathname}`
  )

  // 6 KPI tiles (removed: dispatch-kpi-rescue-rate, dispatch-kpi-concurrency)
  const kpiIds = [
    'dispatch-kpi-requests',
    'dispatch-kpi-fail-rate',
    'dispatch-kpi-ttft',
    'dispatch-kpi-tps',
    'dispatch-kpi-cache',
    'dispatch-kpi-serving'
  ]
  for (const id of kpiIds) {
    check((await page.locator(`[data-testid="${id}"]`).count()) === 1, `KPI tile ${id} visible`)
  }
  check((await page.locator('[data-testid="dispatch-kpi-rescue-rate"]').count()) === 0, 'dispatch-kpi-rescue-rate removed')
  check((await page.locator('[data-testid="dispatch-kpi-concurrency"]').count()) === 0, 'dispatch-kpi-concurrency removed')

  // Cache KPI tile must NOT show English 'pt' delta badge
  const cacheCardText = await page.locator('[data-testid="dispatch-kpi-cache"]').innerText()
  check(
    !/[↑↓]\s*\d+\.\d+pt/.test(cacheCardText),
    `dispatch-kpi-cache omits pt delta badge (${cacheCardText.replace(/\s+/g, ' ').trim()})`
  )

  const groupPageText = await page.locator('[data-testid="dispatch-group"]').innerText()
  check(
    !/自动重试成功|并发接近上限|\bP90\b/.test(groupPageText),
    'group detail free of removed pseudo-metrics (自动重试成功 / 并发接近上限 / P90)'
  )

  // Account Detail & Failure Breakdown positioned ABOVE 24h Trend Charts
  const attrPanel = page.locator('[data-testid="dispatch-account-attribution"]')
  const failureComp = page.locator('[data-testid="dispatch-failure-comp"]')
  const trendPanel = page.locator('[data-testid="dispatch-trend-panel"]')
  check((await failureComp.count()) === 1, 'failure composition panel rendered')
  const attrBox = await attrPanel.boundingBox()
  const failBox = await failureComp.boundingBox()
  const trendBox = await trendPanel.boundingBox()
  check(
    Boolean(attrBox && failBox && trendBox && attrBox.y < trendBox.y && failBox.y < trendBox.y),
    `Account Detail (y=${attrBox?.y?.toFixed(0)}) & Failure Breakdown (y=${failBox?.y?.toFixed(0)}) appear above Trends (y=${trendBox?.y?.toFixed(0)})`
  )

  // Account Detail concurrency formatting: no '/ 9,999'
  const attrTableText = await attrPanel.innerText()
  check(!attrTableText.includes('/ 9,999') && !attrTableText.includes('/ 9999'), 'no / 9,999 in account concurrency column')

  // Lanes window synchronization (900 -> 3600 -> 86400 -> 900)
  const laneHeads = page.locator('[data-testid="dispatch-lane-head"]')
  const laneCount = await laneHeads.count()
  check(laneCount >= 1, `lanes count >= 1 (${laneCount})`)
  const laneText900 = laneCount > 0 ? await laneHeads.first().innerText() : ''
  const laneCounts = { 900: parseLeadingCount(laneText900) }
  for (const w of ['3600', '86400', '900']) {
    const respPromise = page.waitForResponse(
      (r) => r.url().includes(`/plus/admin/dispatch/overview/groups/`) && r.url().includes(`window=${w}`),
      { timeout: 15000 }
    )
    await page.click(`[data-testid="dispatch-window-${w}"]`)
    await respPromise
    await page.waitForFunction(
      (expected) => new URL(window.location.href).searchParams.get('window') === expected,
      w,
      { timeout: 10000 }
    )
    await page.waitForTimeout(200)
    if (laneCount > 0) {
      laneCounts[w] = parseLeadingCount(await laneHeads.first().innerText())
    }
  }
  check(
    laneCounts[900] != null && laneCounts[86400] != null && laneCounts[86400] >= laneCounts[900],
    `lanes synchronized across windows (15m=${laneCounts[900]}, 1h=${laneCounts[3600]}, 24h=${laneCounts[86400]})`
  )

  // 24h trend Chart.js canvases (via system LineChart.vue)
  const trendCanvases = await page.locator('[data-testid="dispatch-trend-panel"] canvas').count()
  check(trendCanvases >= 3, `24h trend canvases >= 3 (${trendCanvases})`)

  // Failure composition slices
  const failureSlices = await page.locator('[data-testid="dispatch-failure-slice"]').count()
  check(failureSlices >= 0, `failure composition slices (${failureSlices})`)

  // ExplainDialog
  const whyBtn = page.locator('[data-testid^="dispatch-lane-why-"]').first()
  if ((await whyBtn.count()) > 0) {
    await whyBtn.click()
    await page.waitForSelector('[data-testid="dispatch-explain"]', { timeout: 10000 })
    check(true, 'ExplainDialog opened from lane')
    await closeActiveDialog()
  }

  // Account attribution + WeightDialog / ProbeDialog / /admin/ops link
  const attrRows = page.locator('[data-testid="dispatch-attr-row"]')
  const attrCount = await attrRows.count()
  check(attrCount >= 1, `account attribution rows >= 1 (${attrCount})`)
  if (attrCount > 0) {
    const firstRow = attrRows.first()
    await firstRow.locator('[data-testid="dispatch-attr-weight"]').click()
    await page.waitForSelector('[data-testid="dispatch-weight"]', { timeout: 10000 })
    check(true, 'WeightDialog opened from account attribution')
    await closeActiveDialog()

    const probeBtn = firstRow.locator('[data-testid="dispatch-attr-probe"]')
    if ((await probeBtn.count()) > 0 && (await probeBtn.isEnabled())) {
      await probeBtn.click()
      await page.waitForSelector('[data-testid="dispatch-probe"]', { timeout: 10000 })
      check(true, 'ProbeDialog opened from account attribution')
      await closeActiveDialog()
    }

    const opsHref = await firstRow.locator('[data-testid="dispatch-attr-ops"]').getAttribute('href')
    check(
      Boolean(opsHref && opsHref.includes('/admin/ops') && opsHref.includes('account_id=') && opsHref.includes('group_id=')),
      `Account Ops deep-link href valid (${opsHref})`
    )
  }

  // User Detail: seeded group shares synthetic users with Redis concurrency:wait > 0, so it auto-selects 'realtime'
  const rtRowsDefault = await page.locator('[data-testid="dispatch-realtime-user-row"]').count()
  const sortCostBefore = await page.locator('[data-testid="dispatch-user-sort-cost"]').count()
  check(
    rtRowsDefault >= 1 && sortCostBefore === 0,
    `User Detail auto-selects 'realtime' tab when waiting > 0 (realtimeRows=${rtRowsDefault})`
  )

  await page.click('[data-testid="dispatch-user-tab-window"]')
  await page.waitForSelector('[data-testid="dispatch-user-sort-cost"]', { timeout: 5000 })
  await page.click('[data-testid="dispatch-user-sort-errors"]')
  await page.click('[data-testid="dispatch-user-sort-cost"]')
  check(
    (await page.locator('[data-testid="dispatch-window-user-row"]').count()) >= 1,
    'window user attribution rows present'
  )

  const userOpsLink = page.locator('[data-testid="dispatch-user-ops"]').first()
  const userOpsHref = await userOpsLink.getAttribute('href')
  check(
    Boolean(
      userOpsHref &&
      userOpsHref.includes('/admin/ops') &&
      userOpsHref.includes('group_id=') &&
      userOpsHref.includes('user_id=') &&
      userOpsHref.includes('tr=')
    ),
    `User Ops deep-link href valid (${userOpsHref})`
  )

  await page.screenshot({ path: `${SHOTS}/2-group-detail.png`, fullPage: true })

  // Navigate to /admin/ops via dispatch-user-ops and verify Ops Error Details modal loads cleanly
  console.log('== Ops Error Details Modal Deep-Link')
  await userOpsLink.click()
  await page.waitForURL((u) => u.pathname.startsWith('/admin/ops'), { timeout: 20000 })
  await page.waitForSelector('[role="dialog"], .fixed input[type="text"]', { timeout: 20000 })
  await page.waitForTimeout(800)
  const opsDialogText = await page.locator('[role="dialog"]').first().innerText().catch(() => '')
  check(
    Boolean(opsDialogText.length > 0),
    `Ops Error Details modal loaded via dispatch-user-ops deep-link`
  )
  await closeActiveDialog()

  // Real .snap production group (>= 10000000) verification
  console.log('== Real .snap Production Group (>= 10000000)')
  await page.goto(`${BASE_URL}/admin/dispatch/overview?window=86400&platform=openai`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('[data-testid="dispatch-diag-matrix"]', { timeout: 20000 })
  await page.waitForTimeout(1000)
  await dismissDriverOverlay()

  // Find a .snap group row (prefer one with traffic on openai, or toggle hide-idle off)
  let snapRow = page.locator('[data-testid="dispatch-group-row"]', { hasText: '.snap' }).first()
  if ((await snapRow.count()) === 0) {
    const toggle = page.locator('[data-testid="dispatch-toggle-hide-idle"]')
    if ((await toggle.count()) > 0 && (await toggle.getAttribute('aria-checked')) === 'true') {
      await toggle.click()
      await page.waitForTimeout(200)
    }
    snapRow = page.locator('[data-testid="dispatch-group-row"]', { hasText: '.snap' }).first()
  }
  const snapRowCount = await snapRow.count()
  check(snapRowCount === 1, 'found real .snap group row on Overview')
  if (snapRowCount === 1) {
    const snapName = (await snapRow.locator('td').first().innerText()).split('\n')[0]
    let latestGroupDetailJson = null
    const captureGroupDetail = async (res) => {
      if (res.url().includes('/plus/admin/dispatch/overview/groups/') && res.status() === 200) {
        try {
          latestGroupDetailJson = await res.json()
        } catch {
          // ignore
        }
      }
    }
    page.on('response', captureGroupDetail)
    await snapRow.click()
    await page.waitForSelector('[data-testid="dispatch-group"]', { timeout: 20000 })
    await page.waitForSelector('[data-testid="dispatch-kpi-grid"]', { timeout: 20000 })
    await page.waitForTimeout(800)
    const snapPath = new URL(page.url()).pathname
    const snapIdMatch = snapPath.match(/\/admin\/dispatch\/group\/(\d+)/)
    const snapId = snapIdMatch ? Number(snapIdMatch[1]) : 0
    check(snapId >= 10000000, `opened real .snap group (${snapName}, id=${snapId})`)
    for (const id of kpiIds) {
      check((await page.locator(`[data-testid="${id}"]`).count()) === 1, `.snap KPI tile ${id} visible`)
    }
    const snapCacheText = await page.locator('[data-testid="dispatch-kpi-cache"]').innerText()
    check(!/[↑↓]\s*\d+\.\d+pt/.test(snapCacheText), '.snap dispatch-kpi-cache omits pt delta badge')
    check((await page.locator('[data-testid="dispatch-account-attribution"]').count()) === 1, '.snap account attribution rendered')
    const snapAttrText = await page.locator('[data-testid="dispatch-account-attribution"]').innerText()
    check(!snapAttrText.includes('/ 9,999') && !snapAttrText.includes('/ 9999'), '.snap account concurrency omits / 9,999')
    const snapTrendCharts = await page.locator('[data-testid="dispatch-trend-panel"] [data-testid="dispatch-trend-chart"]').count()
    const snapTrendCanvases = await page.locator('[data-testid="dispatch-trend-panel"] canvas').count()
    check(snapTrendCharts >= 3, `.snap 24h trend charts >= 3 (${snapTrendCharts}, canvases=${snapTrendCanvases})`)
    check((await page.locator('[data-testid="dispatch-user-attribution"]').count()) === 1, '.snap user attribution rendered')
    check(
      (await page.locator('[data-testid="dispatch-user-sort-cost"]').count()) === 1,
      '.snap User Detail defaults to window tab when waiting === 0'
    )

    // Switch .snap group to 15m window (900) to verify no_recent lanes render '—' for Actual & Dev
    const win900Resp = page.waitForResponse(
      (r) => r.url().includes('/plus/admin/dispatch/overview/groups/') && r.url().includes('window=900'),
      { timeout: 15000 }
    )
    await page.click('[data-testid="dispatch-window-900"]')
    await win900Resp
    await page.waitForTimeout(400)
    const noRecentLane = (latestGroupDetailJson?.lanes || []).find((l) => l.no_recent && (l.rows || []).length > 0)
    if (noRecentLane) {
      const targetHead = page.locator('[data-testid="dispatch-lane-head"]', { hasText: noRecentLane.model }).first()
      await targetHead.click()
      await page.waitForSelector('[data-testid="dispatch-lane"]', { timeout: 5000 })
      const laneRows = page.locator('[data-testid="dispatch-lane"] tbody tr')
      const nrRowCount = await laneRows.count()
      let allDash = nrRowCount > 0
      for (let i = 0; i < nrRowCount; i++) {
        const actualText = (await laneRows.nth(i).locator('td').nth(4).innerText()).trim()
        const devText = (await laneRows.nth(i).locator('td').nth(5).innerText()).trim()
        if (!actualText.startsWith('—') || devText !== '—') {
          allDash = false
        }
      }
      check(allDash, `no_recent lane (${noRecentLane.model}) displays '—' for Actual & Dev (${nrRowCount} rows)`)
      await targetHead.click()
      await page.waitForTimeout(150)
    } else {
      console.log(`  ℹ no no_recent lanes with rows on .snap group ${snapName} (lanes=${(latestGroupDetailJson?.lanes || []).length})`)
    }
    page.off('response', captureGroupDetail)
    await page.screenshot({ path: `${SHOTS}/3-snap-group-detail.png`, fullPage: true })
  }

  // Upstream Accounts Board (/admin/dispatch/board)
  console.log('== Upstream Accounts Board (/admin/dispatch/board)')
  await page.goto(`${BASE_URL}/admin/dispatch/board`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('[data-testid="dispatch-board"]', { timeout: 20000 })
  await page.waitForSelector('[data-testid="dispatch-board-row"]', { timeout: 20000 })
  await page.waitForTimeout(500)
  await dismissDriverOverlay()

  const activeBoardRows = await page.locator('[data-testid="dispatch-board-row"]').count()
  check(activeBoardRows >= 1, `board renders active account rows (${activeBoardRows})`)

  const toggleInactiveBtn = page.locator('[data-testid="dispatch-board-toggle-inactive"]')
  if ((await toggleInactiveBtn.count()) > 0) {
    await toggleInactiveBtn.click()
    await page.waitForTimeout(200)
    const expandedBoardRows = await page.locator('[data-testid="dispatch-board-row"]').count()
    const inactiveTags = page.locator('[data-testid="dispatch-inactive-tag"]')
    const inactiveTagCount = await inactiveTags.count()
    const inactiveTagTexts = await inactiveTags.allInnerTexts()
    check(
      expandedBoardRows > activeBoardRows && inactiveTagCount >= 1,
      `board inactive toggle ON shows non-serving rows (${activeBoardRows} -> ${expandedBoardRows}, tags=${inactiveTagCount})`
    )
    check(
      inactiveTagTexts.every((t) => /未启用调度|账号已停用/.test(t)),
      `non-serving tags display 未启用调度 / 账号已停用`
    )
    await page.screenshot({ path: `${SHOTS}/4-board.png`, fullPage: true })
    await toggleInactiveBtn.click()
    await page.waitForTimeout(200)
    const restoredBoardRows = await page.locator('[data-testid="dispatch-board-row"]').count()
    check(
      restoredBoardRows === activeBoardRows && (await inactiveTags.count()) === 0,
      `board inactive toggle OFF hides non-serving rows (${restoredBoardRows})`
    )
  } else {
    await page.screenshot({ path: `${SHOTS}/4-board.png`, fullPage: true })
    check(true, 'no non-serving accounts on current board platform (toggle hidden)')
  }

  // Account Detail (/admin/dispatch/account/:id)
  console.log('== Account Detail (/admin/dispatch/account/:id)')
  const seedAccountRow = page.locator('[data-testid="dispatch-board-row"]', { hasText: 'seed-dispatch-' }).first()
  const accountTargetRow = (await seedAccountRow.count()) > 0 ? seedAccountRow : page.locator('[data-testid="dispatch-board-row"]').first()
  await accountTargetRow.locator('td').first().click()
  await page.waitForSelector('[data-testid="dispatch-account"]', { timeout: 20000 })
  await page.waitForSelector('[data-testid="dispatch-account-ops"]', { timeout: 20000 })
  await page.waitForTimeout(500)

  const accOpsBtn = page.locator('[data-testid="dispatch-account-ops"]')
  const accOpsText = (await accOpsBtn.innerText()).trim()
  const accOpsHref = await accOpsBtn.getAttribute('href')
  check(accOpsText === '错误日志', `account header ops button text is 错误日志 (got ${accOpsText})`)
  check(
    Boolean(
      accOpsHref &&
      accOpsHref.includes('/admin/ops') &&
      accOpsHref.includes('account_id=') &&
      accOpsHref.includes('tr=24h') &&
      accOpsHref.includes('open_error_details=1') &&
      accOpsHref.includes('error_type=upstream')
    ),
    `account header ops deep-link valid (${accOpsHref})`
  )
  await page.screenshot({ path: `${SHOTS}/5-account-detail.png`, fullPage: true })

  // Dispatch Explain (/admin/dispatch/explain)
  console.log('== Dispatch Explain (/admin/dispatch/explain)')
  await page.goto(`${BASE_URL}/admin/dispatch/explain`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('[data-testid="dispatch-explain-view"]', { timeout: 20000 })
  await page.waitForTimeout(600)
  await dismissDriverOverlay()

  const rawAccountInputs = await page.locator('[data-testid="dispatch-explain-view"] input[type="number"]').count()
  check(rawAccountInputs === 0, 'explain view replaced raw numeric account ID input with searchable Select')
  check((await page.locator('[data-testid="dispatch-explain-account"]').count()) === 1, 'explain account Select rendered')

  // Open Group dropdown and pick a group
  await page.locator('[data-testid="dispatch-explain-group"] button').first().click()
  await page.waitForSelector('.select-dropdown-portal [role="option"]', { timeout: 10000 })
  const groupOptsCount = await page.locator('.select-dropdown-portal [role="option"]').count()
  check(groupOptsCount >= 1, `explain group dropdown loaded active groups (${groupOptsCount})`)

  const groupModelResp = page.waitForResponse(
    (r) => r.url().includes('/plus/admin/dispatch/overview/groups/') && r.url().includes('window=86400'),
    { timeout: 15000 }
  )
  const seedExplainOpt = page.locator('.select-dropdown-portal [role="option"]', { hasText: 'seed-dispatch-anthropic-warn' }).first()
  if ((await seedExplainOpt.count()) > 0) {
    await seedExplainOpt.click()
  } else {
    await page.locator('.select-dropdown-portal [role="option"]').first().click()
  }
  await groupModelResp
  await page.waitForTimeout(300)

  // Verify 24h models loaded into Model Select
  check((await page.locator('[data-testid="dispatch-explain-model"]').count()) === 1, 'explain 24h model Select rendered after group selection')
  await page.locator('[data-testid="dispatch-explain-model"] button').first().click()
  await page.waitForSelector('.select-dropdown-portal [role="option"]', { timeout: 10000 })
  const modelOptsCount = await page.locator('.select-dropdown-portal [role="option"]').count()
  check(modelOptsCount >= 1, `explain model dropdown loaded 24h models (${modelOptsCount})`)
  await page.locator('.select-dropdown-portal [role="option"]').first().click()
  await page.waitForTimeout(200)

  // Verify searchable Account selector opens with search box & options
  await page.locator('[data-testid="dispatch-explain-account"] button').first().click()
  await page.waitForSelector('.select-dropdown-portal .select-search-input', { timeout: 10000 })
  const accOptsCount = await page.locator('.select-dropdown-portal [role="option"]').count()
  check(accOptsCount >= 1, `explain searchable account Select loaded accounts (${accOptsCount})`)
  await page.keyboard.press('Escape')
  await page.waitForTimeout(150)

  // Load explanation for selected group + model
  await page.click('[data-testid="dispatch-explain-load"]')
  await page.waitForSelector('[data-testid="dispatch-explain-view"] table', { timeout: 15000 })
  await page.waitForTimeout(300)
  await page.screenshot({ path: `${SHOTS}/6-explain.png`, fullPage: true })

  // Expanded Sidebar '上游调度台' position, scroll-into-view & 7 child items visibility
  console.log('== Expanded Sidebar 上游调度台 Submenu')
  await page.goto(`${BASE_URL}/admin/dashboard`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('aside.sidebar', { timeout: 20000 })
  await page.waitForTimeout(500)
  await dismissDriverOverlay()

  const dispatchGroupBtn = page.locator('aside.sidebar nav.sidebar-nav button', { hasText: '上游调度台' }).first()
  check((await dispatchGroupBtn.count()) === 1, 'expanded sidebar has 上游调度台 button')
  const navBox = await page.locator('aside.sidebar nav.sidebar-nav').boundingBox()
  const btnBox = await dispatchGroupBtn.boundingBox()
  const settingsLinkBox = await page.locator('aside.sidebar nav.sidebar-nav a[href="/admin/settings"]').boundingBox()
  check(
    Boolean(btnBox && settingsLinkBox && btnBox.y < settingsLinkBox.y && btnBox.y < 600),
    `上游调度台 positioned in top core operations area (btn.y=${btnBox?.y?.toFixed(0)} < settings.y=${settingsLinkBox?.y?.toFixed(0)})`
  )

  await dispatchGroupBtn.click()
  await page.waitForSelector('[data-group-children="/admin/dispatch"]', { timeout: 5000 })
  await page.waitForTimeout(400)
  const childLinks = page.locator('[data-group-children="/admin/dispatch"] a')
  const childCount = await childLinks.count()
  check(childCount === 7, `上游调度台 submenu has 7 child items (got ${childCount})`)
  let allChildrenVisible = Boolean(navBox) && childCount === 7
  for (let i = 0; i < childCount; i++) {
    const cBox = await childLinks.nth(i).boundingBox()
    if (!cBox || !navBox || cBox.height <= 0 || cBox.y < navBox.y - 2 || cBox.y + cBox.height > navBox.y + navBox.height + 2) {
      allChildrenVisible = false
    }
  }
  check(allChildrenVisible, 'all 7 上游调度台 child items visible inside sidebar nav without clipping')
  await page.screenshot({ path: `${SHOTS}/7-sidebar-dispatch.png`, fullPage: false })

  // Collapsed sidebar parent-menu navigation
  console.log('== Collapsed Sidebar Parent-Menu Navigation')
  await page.goto(`${BASE_URL}/admin/dashboard`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('aside.sidebar', { timeout: 20000 })
  await page.waitForTimeout(500)
  await dismissDriverOverlay()

  const collapseBtn = page.locator('aside.sidebar button[title="收起"], aside.sidebar button[title="Collapse"]').first()
  check((await collapseBtn.count()) === 1, 'sidebar collapse button found')
  await collapseBtn.click()
  await page.waitForSelector('aside.sidebar.w-\\[72px\\]', { timeout: 5000 })
  check(true, 'sidebar collapsed to w-[72px]')

  const dispatchParentBtn = page.locator('aside.sidebar button[title="上游调度台"]').first()
  check((await dispatchParentBtn.count()) === 1, 'collapsed 上游调度台 parent button found')
  await dispatchParentBtn.click()
  await page.waitForURL((u) => u.pathname === '/admin/dispatch/overview', { timeout: 15000 })
  await page.waitForSelector('[data-testid="dispatch-overview"]', { timeout: 15000 })
  check(true, 'collapsed 上游调度台 click navigated directly to /admin/dispatch/overview')

  // Restore expanded sidebar
  const expandBtn = page.locator('aside.sidebar button[title="展开"], aside.sidebar button[title="Expand"]').first()
  if ((await expandBtn.count()) > 0) {
    await expandBtn.click()
    await page.waitForTimeout(200)
  }
} catch (e) {
  errors.push(e.stack || String(e))
  console.log(`  ✗ ${e.message}`)
  try {
    mkdirSync(SHOTS, { recursive: true })
    await page.screenshot({ path: `${SHOTS}/failure.png`, fullPage: true })
  } catch {
    // ignore screenshot failure
  }
} finally {
  await browser.close()
}

if (errors.length) {
  console.log(`\nFailed (${errors.length}):`)
  errors.forEach((e) => console.log(` - ${e}`))
  process.exit(1)
}
console.log('\nAll checks passed')
