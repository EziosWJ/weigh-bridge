import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { setTimeout as delay } from 'node:timers/promises';
import { chromium } from 'playwright';

const base = 'http://127.0.0.1:4196';
const vite = spawn(process.execPath, ['node_modules/vite/bin/vite.js', '--host', '127.0.0.1', '--port', '4196', '--strictPort'], {
  cwd: new URL('..', import.meta.url), stdio: 'ignore',
  env: process.env,
});
let browser;
const deadline = setTimeout(() => { vite.kill('SIGTERM'); void browser?.close(); }, 120_000);

const background = (page, selector) => page.locator(selector).evaluate(el => getComputedStyle(el).backgroundColor);
const color = (page, selector) => page.locator(selector).evaluate(el => getComputedStyle(el).color);

try {
  for (let n = 0; n < 80; n++) {
    try { if ((await fetch(`${base}/tests/workbench-theme.html`)).ok) break; } catch { /* Starting. */ }
    await delay(100);
  }
  browser = await chromium.launch({ headless: true });
  const page = await browser.newPage({ viewport: { width: 1366, height: 768 } });
  page.setDefaultTimeout(15_000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));

  await page.goto(`${base}/tests/workbench-theme.html`);
  await page.locator('.workbench-topbar').waitFor();

  assert.equal(await page.locator('html').getAttribute('data-workbench-theme'), 'light');
  assert.equal(await background(page, '.weighing-workbench'), 'rgb(232, 238, 245)');
  assert.equal(await background(page, '.workbench-topbar'), 'rgb(247, 249, 252)');
  await page.screenshot({ path: '/tmp/workbench-theme-light.png', fullPage: true });

  const toggle = page.getByRole('button', { name: '暗色模式' });
  assert.equal(await toggle.getAttribute('aria-pressed'), 'false');
  await toggle.click();
  await page.waitForFunction(() => document.documentElement.dataset.workbenchTheme === 'dark');

  assert.equal(await toggle.getAttribute('aria-pressed'), 'true');
  assert.equal(await background(page, '.weighing-workbench'), 'rgb(13, 20, 28)');
  assert.equal(await background(page, '.workbench-topbar'), 'rgb(17, 26, 36)');
  assert.equal(await background(page, '.weighing-vehicle-bar'), 'rgb(21, 30, 40)');
  assert.equal(await color(page, '.workbench-brand h1'), 'rgb(223, 232, 242)');
  assert.equal(await page.evaluate(() => window.localStorage.getItem('weighbridge.workbench.theme')), 'dark');
  await page.screenshot({ path: '/tmp/workbench-theme-dark.png', fullPage: true });

  await page.getByRole('button', { name: '接管操作权' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.waitFor();
  assert.equal(await background(page, '[role="dialog"]'), 'rgb(21, 30, 40)');
  assert.equal(await color(page, '[role="dialog"] [id$="-title"], [role="dialog"] h2'), 'rgb(230, 238, 247)');
  await page.screenshot({ path: '/tmp/workbench-theme-dialog.png' });
  await page.keyboard.press('Escape');
  await dialog.waitFor({ state: 'detached' });

  await page.reload();
  await page.locator('.workbench-topbar').waitFor();
  assert.equal(await page.locator('html').getAttribute('data-workbench-theme'), 'dark');
  assert.equal(await background(page, '.weighing-workbench'), 'rgb(13, 20, 28)');

  await page.getByRole('button', { name: '暗色模式' }).click();
  await page.waitForFunction(() => document.documentElement.dataset.workbenchTheme === 'light');
  assert.equal(await background(page, '.weighing-workbench'), 'rgb(232, 238, 245)');
  assert.equal(await page.evaluate(() => window.localStorage.getItem('weighbridge.workbench.theme')), 'light');

  for (const [width, height] of [[1366, 768], [1280, 720], [1100, 768], [1024, 768], [390, 844]]) {
    await page.setViewportSize({ width, height });
    const layout = await page.evaluate(() => ({
      scrollWidth: document.documentElement.scrollWidth,
      clientWidth: document.documentElement.clientWidth,
      topbarHeight: document.querySelector('.workbench-topbar')?.getBoundingClientRect().height,
    }));
    assert.ok(layout.scrollWidth <= layout.clientWidth, `${width}px 不出现横向溢出`);
    if (width >= 1100) assert.ok(Number(layout.topbarHeight) >= 48 && Number(layout.topbarHeight) <= 56, `${width}px 顶栏高度保持 48~56px`);
  }
  assert.deepEqual(errors, []);
  console.log('工作台暗色模式通过：默认浅色、切换令牌、弹窗继承、刷新持久化、切回浅色、无横向溢出。');
} finally {
  clearTimeout(deadline);
  await browser?.close();
  vite.kill('SIGTERM');
}
