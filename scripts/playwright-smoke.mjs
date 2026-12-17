// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

// Playwright smoke test of the live Mycelium operator UI + dashboard
// + elastic-capability transition flow. Drives a real Chromium browser
// against the live coordinator on RigRun (100.109.172.64:8094) and
// captures screenshots at each phase.
//
// Run from rigrun-desktop dir (so node_modules/playwright resolves):
//   cd D:/projects/rigrun/rigrun-desktop
//   node ../../mycelium/bundle/playwright-smoke.mjs

import { chromium } from 'playwright';
import { setTimeout as sleep } from 'node:timers/promises';
import { mkdirSync, writeFileSync } from 'node:fs';

const BASE = process.env.MYCELIUM_BASE || 'http://100.109.172.64:8094';
const SHOTS = './shots';
mkdirSync(SHOTS, { recursive: true });

function log(msg) { console.log(`[smoke] ${msg}`); }

async function shot(page, name) {
  const path = `${SHOTS}/${name}.png`;
  await page.screenshot({ path, fullPage: true });
  log(`screenshot saved: ${path}`);
  return path;
}

async function getJSON(page, url) {
  return await page.evaluate(async (u) => {
    const r = await fetch(u);
    return r.json();
  }, url);
}

async function postJSON(page, url, body = {}) {
  return await page.evaluate(async ({ u, b }) => {
    const r = await fetch(u, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(b),
    });
    return { status: r.status, body: await r.text() };
  }, { u: url, b: body });
}

async function tierState(page) {
  const d = await getJSON(page, `${BASE}/mesh/dashboard.json`);
  return {
    healthy: d.workers_healthy,
    total: d.workers_total,
    tier: d.active_tier?.label,
    next: d.next_tier?.label || null,
    need: d.next_tier_devices_needed,
    events: (d.tier_events || []).length,
  };
}

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok, detail });
  log(`${ok ? '✓' : '✗'} ${name}${detail ? ' — ' + detail : ''}`);
}

(async () => {
  const browser = await chromium.launch({ headless: true });
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();

  // --- PHASE 1: operator UI loads, status pill is GREEN at 6/6 ---
  log('phase 1: operator UI healthy state');
  await page.goto(`${BASE}/`, { waitUntil: 'networkidle', timeout: 30000 });
  await sleep(2500);  // first dashboard.json poll
  await shot(page, '01-operator-healthy');

  const badge1 = await page.locator('#badgeLabel').textContent();
  const explain1 = await page.locator('#explainer').textContent();
  check('operator pill is "AI Ready" at 6/6',
        badge1?.toLowerCase() === 'ai ready',
        `pill="${badge1}" explainer="${explain1}"`);
  check('explainer mentions Gemma-4-26B at full strength',
        explain1?.includes('Gemma-4-26B') && explain1?.includes('Full strength'),
        explain1);

  // --- PHASE 2: send a chat through the operator UI ---
  log('phase 2: send chat via operator UI');
  await page.fill('#t', 'Reply with five words.');
  await page.click('#send');
  await sleep(8000);   // give it time to stream
  await shot(page, '02-operator-chat-sent');

  const botMsgs = await page.locator('.msg.bot .body').allTextContents();
  const lastBot = botMsgs.length ? botMsgs[botMsgs.length - 1].trim() : '';
  check('chat returned a non-empty reply',
        lastBot.length > 5, `reply="${lastBot.slice(0,80)}"`);
  check('reply triggered TAK / Notes action buttons',
        await page.locator('.msg.bot .actions').count() > 0,
        '');

  // --- PHASE 3: dashboard shows 6/6 + adaptive headline ---
  log('phase 3: dashboard healthy state');
  await page.goto(`${BASE}/dashboard`, { waitUntil: 'networkidle', timeout: 30000 });
  await sleep(2500);
  await shot(page, '03-dashboard-healthy');

  const heroTitle = await page.locator('#heroTitle').textContent();
  const kHealthy = await page.locator('#kHealthy').textContent();
  check('dashboard hero says "6 teammates running one shared brain"',
        heroTitle?.includes('6') && heroTitle?.toLowerCase().includes('teammate'),
        heroTitle);
  check('headline counter shows 6/6',
        kHealthy?.includes('6/6'), `kHealthy="${kHealthy}"`);
  check('demo bar visible (MYCELIUM_DEMO=1)',
        await page.locator('#demoBar').isVisible(), '');

  const tilesCount = await page.locator('.tile').count();
  check('exactly 6 worker tiles rendered',
        tilesCount === 6, `count=${tilesCount}`);

  // --- PHASE 4: trigger half-mesh-dies, verify tier downgrade ---
  log('phase 4: kill half the mesh, verify tier downgrade + toast');
  const before = await tierState(page);
  log(`before kill: tier=${before.tier} healthy=${before.healthy}/${before.total}`);

  await page.click('button[data-sc="half-mesh-dies"]');
  // Wait long enough for kill + 10s health-poll cycle to fire transition.
  await sleep(15000);
  await shot(page, '04-dashboard-half-dead');

  const after = await tierState(page);
  log(`after kill: tier=${after.tier} healthy=${after.healthy}/${after.total} events=${after.events}`);
  check('healthy worker count dropped to 3 or fewer',
        after.healthy <= 3, `healthy=${after.healthy}`);
  check('active tier downgraded to Granite-4.1',
        after.tier === 'Granite-4.1', `tier=${after.tier}`);
  check('downgrade event recorded',
        after.events > before.events,
        `before=${before.events} after=${after.events}`);

  // --- PHASE 5: switch to operator UI, verify toast + pill changed ---
  log('phase 5: operator UI shows degraded state + Granite-4.1');
  await page.goto(`${BASE}/`, { waitUntil: 'networkidle', timeout: 30000 });
  await sleep(3000);
  await shot(page, '05-operator-degraded');

  const badge5 = await page.locator('#badgeLabel').textContent();
  const explain5 = await page.locator('#explainer').textContent();
  check('operator pill flipped to "AI Local Only"',
        badge5?.toLowerCase().includes('local'),
        `pill="${badge5}"`);
  check('explainer says running Granite-4.1',
        explain5?.includes('Granite-4.1'),
        explain5);
  check('explainer hints "add N teammates to unlock Gemma-4-26B"',
        explain5?.toLowerCase().includes('unlock') &&
        explain5?.includes('Gemma-4-26B'),
        explain5);

  // --- PHASE 6: send a chat in degraded mode, verify still works ---
  log('phase 6: chat via Granite-4.1 fallback');
  await page.fill('#t', 'Say hi in three words.');
  await page.click('#send');
  await sleep(6000);
  await shot(page, '06-operator-degraded-chat');

  const botMsgs6 = await page.locator('.msg.bot .body').allTextContents();
  const lastBot6 = botMsgs6.length ? botMsgs6[botMsgs6.length - 1].trim() : '';
  check('chat still answered when on fallback',
        lastBot6.length > 0, `reply="${lastBot6.slice(0,80)}"`);

  // --- PHASE 7: respawn workers, verify upgrade transition ---
  log('phase 7: respawn workers, verify upgrade');
  await postJSON(page, `${BASE}/demo/respawn/3`);
  await postJSON(page, `${BASE}/demo/respawn/4`);
  await postJSON(page, `${BASE}/demo/respawn/5`);
  await sleep(20000);   // workers need ~85s on cold cache, but warm cache is faster
  await shot(page, '07-operator-upgrade-pending');

  // Now check dashboard for upgrade event
  await page.goto(`${BASE}/dashboard`, { waitUntil: 'networkidle' });
  await sleep(3000);
  await shot(page, '08-dashboard-recovered');

  const final = await tierState(page);
  log(`final: tier=${final.tier} healthy=${final.healthy}/${final.total} events=${final.events}`);
  check('healthy worker count climbed back to 4+',
        final.healthy >= 4, `healthy=${final.healthy}`);
  check('active tier upgraded to Gemma-4-26B',
        final.tier === 'Gemma-4-26B', `tier=${final.tier}`);
  check('upgrade event recorded',
        final.events > after.events,
        `after=${after.events} final=${final.events}`);

  // --- summary ---
  await browser.close();
  const pass = results.filter(r => r.ok).length;
  const fail = results.filter(r => !r.ok).length;
  log(`========================================`);
  log(`SMOKE TEST: ${pass} passed, ${fail} failed`);
  for (const r of results.filter(x => !x.ok)) {
    log(`  FAIL: ${r.name} — ${r.detail}`);
  }
  writeFileSync(`${SHOTS}/results.json`, JSON.stringify(results, null, 2));
  process.exit(fail > 0 ? 1 : 0);
})().catch(e => {
  console.error('[smoke] fatal:', e);
  process.exit(2);
});
