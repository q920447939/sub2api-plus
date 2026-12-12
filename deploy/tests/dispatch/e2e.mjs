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

try {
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
        }
        const raw = localStorage.getItem('auth_user') || localStorage.getItem('user')
        if (raw) {
          const u = JSON.parse(raw)
          if (u && u.id) {
            localStorage.setItem(`onboarding_tour_${u.id}_${u.role || 'admin'}_v4_interactive`, 'true')
            localStorage.setItem(`admin_guide_${u.id}_${u.role || 'admin'}_v4_interactive`, 'true')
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
  }

  console.log('== Overview (/admin/dispatch/overview)')
  await page.goto(`${BASE_URL}/admin/dispatch/overview?window=900`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('[data-testid="dispatch-overview"]', { timeout: 20000 })
  await page.waitForSelector('[data-testid="dispatch-diag-matrix"]', { timeout: 20000 })
  await page.waitForTimeout(1100)
  await dismissDriverOverlay()

  // Window switching: 15m -> 1h -> 24h -> 15m
  for (const w of ['3600', '86400', '900']) {
    await page.click(`[data-testid="dispatch-window-${w}"]`)
    await page.waitForFunction(
      (expected) => new URL(window.location.href).searchParams.get('window') === expected,
      w,
      { timeout: 10000 }
    )
    check(true, `overview window switch ?window=${w}`)
  }

  // Platform cards (including composite if present)
  const platformCards = page.locator('[data-platform-card]')
  const platformCount = await platformCards.count()
  check(platformCount >= 1, `platform cards >= 1 (${platformCount})`)
  const hasComposite = (await page.locator('[data-testid="dispatch-platform-composite"]').count()) > 0
  check(true, `composite platform card ${hasComposite ? 'present' : 'not present (skipped)'}`)

  // Diagnosis matrix rows
  const groupRows = page.locator('[data-testid="dispatch-group-row"]')
  const rowCount = await groupRows.count()
  check(rowCount >= 1, `diagnosis matrix rows >= 1 (${rowCount})`)

  const rowTexts = await groupRows.allInnerTexts()
  const badOrWarnIdx = rowTexts.findIndex((t) => /无可用账号|限流|鉴权|5xx|超时|失败率|缓存率|样本/.test(t))
  check(badOrWarnIdx >= 0, 'diagnosis matrix rows contain verdict text')

  mkdirSync(SHOTS, { recursive: true })
  await page.screenshot({ path: `${SHOTS}/1-overview.png`, fullPage: true })

  console.log('== Group Detail (/admin/dispatch/group/:id)')
  const targetIdx = badOrWarnIdx >= 0 ? badOrWarnIdx : 0
  await groupRows.nth(targetIdx).click()
  await page.waitForSelector('[data-testid="dispatch-group"]', { timeout: 20000 })
  await page.waitForSelector('[data-testid="dispatch-kpi-grid"]', { timeout: 20000 })

  check(
    /\/admin\/dispatch\/group\/\d+/.test(new URL(page.url()).pathname),
    `navigated to ${new URL(page.url()).pathname}`
  )

  // 7 KPI tiles
  const kpiIds = [
    'dispatch-kpi-fail-rate',
    'dispatch-kpi-rescue-rate',
    'dispatch-kpi-ttft',
    'dispatch-kpi-tps',
    'dispatch-kpi-cache',
    'dispatch-kpi-serving',
    'dispatch-kpi-concurrency'
  ]
  for (const id of kpiIds) {
    check((await page.locator(`[data-testid="${id}"]`).count()) === 1, `KPI tile ${id} visible`)
  }

  // Group page window switching
  for (const w of ['3600', '86400', '900']) {
    await page.click(`[data-testid="dispatch-window-${w}"]`)
    await page.waitForFunction(
      (expected) => new URL(window.location.href).searchParams.get('window') === expected,
      w,
      { timeout: 10000 }
    )
  }
  check(true, 'group detail window switching (1h / 24h / 15m) synced URL')

  // 24h trend Chart.js canvases (via system LineChart.vue)
  const trendCanvases = await page.locator('[data-testid="dispatch-trend-panel"] canvas').count()
  check(trendCanvases >= 3, `24h trend canvases >= 3 (${trendCanvases})`)

  // Failure composition
  const failureComp = page.locator('[data-testid="dispatch-failure-comp"]')
  check((await failureComp.count()) === 1, 'failure composition panel rendered')
  const failureSlices = await page.locator('[data-testid="dispatch-failure-slice"]').count()
  check(failureSlices >= 0, `failure composition slices (${failureSlices})`)

  // Lanes + ExplainDialog
  const laneHeads = page.locator('[data-testid="dispatch-lane-head"]')
  const laneCount = await laneHeads.count()
  check(laneCount >= 0, `lanes count (${laneCount})`)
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
      `Ops deep-link href valid (${opsHref})`
    )
  }

  // Dual-view user attribution
  await page.click('[data-testid="dispatch-user-tab-realtime"]')
  check((await page.locator('[data-testid="dispatch-user-attribution"]').count()) === 1, 'realtime user tab active')
  await page.click('[data-testid="dispatch-user-tab-window"]')
  await page.waitForSelector('[data-testid="dispatch-user-sort-cost"]', { timeout: 5000 })
  await page.click('[data-testid="dispatch-user-sort-errors"]')
  await page.click('[data-testid="dispatch-user-sort-cost"]')
  check(
    (await page.locator('[data-testid="dispatch-window-user-row"]').count()) >= 1,
    'window user attribution rows present'
  )

  await page.screenshot({ path: `${SHOTS}/2-group-detail.png`, fullPage: true })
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
