import { startTestPostgres } from '../../scripts/test-postgres.mjs';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdtemp, rm, readFile, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright';

const root = fileURLToPath(new URL('../..', import.meta.url));
const directory = await mkdtemp(join(tmpdir(), 'weighbridge-master-'));
const api = 'http://127.0.0.1:18085';
const web = 'http://127.0.0.1:4185';
const mockUrl = 'http://127.0.0.1:18090';
const children = [];
let browser;
let postgres;
let cameraServer;
let page;
const workflowResponses = [];
const env = { ...process.env, GOCACHE: resolve(root, '.task/go-build'), APP_ENV: 'test', APP_CONFIG_PROFILE: '', APP_JWT__SECRET: 'isolated-browser-test-secret-never-deployed', APP_FILE__STORAGE_ROOT: join(directory, 'uploads'), APP_HTTP__ADDRESS: '127.0.0.1:18085', APP_MONITORING__ENABLED: 'false', APP_WEIGHING__IMAGE_DIR: join(directory, 'agent-images') };
function start(command, args, cwd, extraEnv = {}) {
  const child = spawn(command, args, { cwd, env: { ...env, ...extraEnv }, detached: true, stdio: ['ignore', 'pipe', 'pipe'] });
  child.output = '';
  child.stdout.on('data', data => { child.output += data; });
  child.stderr.on('data', data => { child.output += data; });
  children.push(child);
  return child;
}
async function finish(child) { await new Promise((ok, fail) => { child.once('error', fail); child.once('exit', code => code === 0 ? ok() : fail(new Error(child.output))); }); }
async function ready(url, child) {
  for (let n = 0; n < 100; n++) {
    if (child.exitCode !== null) throw new Error(child.output);
    try { if ((await fetch(url)).ok) return; } catch { /* Startup remains bounded. */ }
    await delay(150);
  }
  throw new Error(`Server did not become ready: ${url}\n${child.output}`);
}
async function login(page, username, password = 'admin123') {
  await page.goto(`${web}/login`);
  await page.getByPlaceholder('请输入用户名', { exact: true }).fill(username);
  await page.getByPlaceholder('请输入密码', { exact: true }).fill(password);
  await page.getByRole('button', { name: '登录', exact: true }).click();
  await page.waitForURL(url => !url.pathname.startsWith('/login'));
}
const deadline = setTimeout(() => { for (const child of children) { try { if(child.exitCode===null) process.kill(-child.pid, 'SIGTERM'); } catch { /* Already exited. */ } } }, 300_000);
try {
  postgres = await startTestPostgres();
  Object.assign(env, postgres.env);
  await finish(start('go', ['run', './cmd/migrate', 'up', '--kind', 'all'], resolve(root, 'server')));
  await finish(start('go', ['run', './cmd/local-admin-init'], resolve(root, 'server'), {WEIGHBRIDGE_ADMIN_PASSWORD:'admin-browser-password-123'}));
  const server = start('go', ['run', './cmd/api'], resolve(root, 'server'));
  const vite = start(process.execPath, ['node_modules/vite/bin/vite.js', '--host', '127.0.0.1', '--port', '4185', '--strictPort'], resolve(root, 'web'), { VITE_API_BASE_URL: api });
  await Promise.all([ready(`${api}/ready`, server), ready(`${web}/login`, vite)]);
  browser = await chromium.launch({ headless: true, ...(process.env.PLAYWRIGHT_EXECUTABLE_PATH ? { executablePath: process.env.PLAYWRIGHT_EXECUTABLE_PATH } : {}) });
  const admin = await browser.newContext({ viewport: { width: 1366, height: 768 }, acceptDownloads: true });
  page = await admin.newPage();
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  page.on('response', async response => { if(response.url().includes('/api/weighing/') && !response.url().endsWith('/device-detail') && !response.url().includes('/agent-images/')) { const body = await response.text().catch(()=>''); workflowResponses.push({url:response.url(),status:response.status(),body:body.slice(0,1200)}); if(workflowResponses.length>20)workflowResponses.shift(); } });
  page.setDefaultTimeout(8000);
  await login(page, 'admin', 'admin-browser-password-123');
  const token = await page.evaluate(() => JSON.parse(localStorage.getItem('react-admin-auth')).token);
  const call = async (path, method = 'GET', body) => {
    const response = await fetch(`${api}${path}`, { method, headers: { Authorization: token, 'Content-Type': 'application/json' }, ...(body ? { body: JSON.stringify(body) } : {}) });
    const payload = await response.json();
    assert.equal(payload.code, 200, payload.message);
    return payload.data;
  };
  // ADR 0033: a fresh database starts unconfigured; the administrator installs
  // the head-office assigned site code before starting business.
  const freshStatus = await call('/api/weighing/local-status');
  if (!freshStatus.configured) await call('/api/weighing/site-config/initialize', 'POST', {siteCode:'F001', scaleCode:'WB01'});
  assert.deepEqual(await call('/api/weighing/local-status'), {siteCode:'F001',scaleCode:'WB01',configured:true,initialized:true}, '安装时填写厂区编码后本厂身份固定，不要求第二名操作员');
  const connection = await call(`/api/weighing/site-config/connection?serverUrl=${encodeURIComponent(api)}`);
  const agentConfig = join(directory, 'local-agent.json');
  await writeFile(agentConfig, JSON.stringify(connection), {mode:0o600});
  const mock = start('go', ['run', './cmd/agent-mock', '--config', agentConfig, '--listen', '127.0.0.1:18090'], resolve(root, 'server'));
  await ready(`${mockUrl}/api/state`, mock);
  // The Server now acquires formal images directly; use a local HTTP source so
  // the business loop exercises the real camera module rather than Agent uploads.
  const cameraJpeg = Buffer.from('/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAACf/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AVN//2Q==', 'base64');
  cameraServer = createServer((_request, response) => { response.writeHead(200, { 'Content-Type': 'image/jpeg', 'Cache-Control': 'no-store' }); response.end(cameraJpeg); });
  await new Promise(ok => cameraServer.listen(0, '127.0.0.1', ok));
  const cameraPort = cameraServer.address().port;
  for (const name of ['入口相机', '出口相机']) {
    await call('/api/weighing/cameras', 'POST', { name, sourceUrl: `http://127.0.0.1:${cameraPort}/${encodeURIComponent(name)}`, captureEnabled: true, enabled: true });
  }
  const recognitionCameras = (await call('/api/weighing/cameras')).cameras;
  assert.equal(recognitionCameras.length, 2, 'two named cameras are configured in the Server module');
  for (const [index, camera] of recognitionCameras.entries()) await call(`/api/weighing/cameras/${camera.id}/events`, 'PUT', { serialNumber: `synthetic-camera-${index}`, enabled: true, timeoutSeconds: 180 });
  const operatorRole = (await call('/api/system/role/options')).find(row => row.roleCode === 'WEIGHING_OPERATOR');
  assert.ok(operatorRole, 'fresh database must seed the weighing operator role');
  for (const [username,nickname] of [['operator-one','现场操作员甲']]) {
    await call('/api/system/user', 'POST', {username,nickname,status:1});
    const users = await call('/api/system/user/page?page=1&pageSize=500');
    const user = users.records.find(row => row.username === username);
    assert.ok(user, `create ${username}`);
    await call(`/api/system/user/${user.id}/roles`, 'PUT', {roleIds:[operatorRole.id]});
    await call(`/api/weighing/users/${user.id}/sites`, 'PUT', {grants:[{siteCode:'F001',canOperate:1}]});
  }
  assert.deepEqual(await call('/api/weighing/local-status'), {siteCode:'F001',scaleCode:'WB01',configured:true,initialized:true}, 'one named authorized operator is enough for business workflow');
  const oldCache = await page.evaluate(() => { localStorage.setItem('master-unrelated-sentinel', 'keep'); const legacy=JSON.stringify({legacySentinel:'keep-original',tasks:[{id:'browser-only-task',plate:'晋A99999'}]}); localStorage.setItem('weighbridge-phase2a-v1',legacy); return legacy; });
  await page.goto(`${web}/weighing/materials/new`);
  await page.locator('#material-name').fill('服务端冒烟高粱');
  await page.getByLabel('规格／等级', { exact: true }).fill('一级');
  await page.getByRole('button', { name: '保存物料', exact: true }).click();
  await page.getByRole('heading', { name: '物料资料', exact: true }).waitFor();
  await page.getByRole('link', { name: '服务端冒烟高粱', exact: true }).waitFor();
  await page.reload();
  await page.getByRole('link', { name: '服务端冒烟高粱', exact: true }).waitFor();
  await page.goto(`${web}/weighing/parties/new`);
  await page.locator('#party-name').fill('服务端个人供运人');
  await page.locator('#party-nature').selectOption('individual');
  await page.getByRole('checkbox', { name: '承运商', exact: true }).check();
  await page.getByRole('checkbox', { name: '客户', exact: true }).check();
  await page.getByRole('button', { name: '添加联系人', exact: true }).click();
  await page.getByLabel('姓名（联系人1）', { exact: false }).fill('业务联系人');
  await page.getByRole('button', { name: '保存往来主体', exact: true }).click();
  await page.getByRole('heading', { name: '往来主体资料', exact: true }).waitFor();
  await page.getByRole('link', { name: '服务端个人供运人', exact: true }).waitFor();
  assert.equal(await page.evaluate(() => localStorage.getItem('master-unrelated-sentinel')), 'keep');
  assert.equal(await page.evaluate(() => localStorage.getItem('weighbridge-phase2a-v1')), oldCache);
  // The header shortcut opens one reusable local workbench window.
  await page.goto(`${web}/weighing/tasks`);
  console.log('browser: master data ready; opening the local workbench', await page.evaluate(() => ({name:window.name,url:location.href})), errors);
  assert.notEqual(await page.evaluate(() => window.name),'weighbridge-workbench','离开工作台后不得占用独立窗口名称');
  await page.locator('header').getByRole('link',{name:'称重工作台',exact:true}).waitFor();
  const popupPromise=admin.waitForEvent('page');
  await page.locator('header').getByRole('link',{name:'称重工作台',exact:true}).click();
  const popup=await popupPromise;
  await popup.getByRole('heading',{name:'称重工作台',exact:true}).waitFor();
  assert.equal(await popup.getByRole('navigation',{name:'主导航'}).count(),0);
  assert.match(await popup.locator('.workbench-brand').innerText(),/本厂地磅/);
  const pageCount=admin.pages().length;
  await page.locator('header').getByRole('link',{name:'称重工作台',exact:true}).click();
  await delay(150);assert.equal(admin.pages().length,pageCount);
  await popup.close();

  // Exercise real persisted metadata and the real workbench without storing
  // manufacturer images or touching any physical devices.
  const candidatePage = await admin.newPage();
  candidatePage.setDefaultTimeout(10000);
  const initialCandidates = candidatePage.waitForResponse(response => response.url().includes('/plate-candidates?') && response.status() === 200);
  await candidatePage.goto(`${web}/weighing/workbench?scale=WB01`);
  await initialCandidates;
  const pushPlate = async (index, eventId, plate) => {
    const response = await fetch(`${api}/api/v1/event/pull`, { method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({ operator:'CarLicenseSnapshot', deviceInfo:{serialNumber:`synthetic-camera-${index}`}, info:{eventId,time:new Date(Date.now()-1000).toISOString(),carLicenseAttriInfo:{Number:plate}} }) });
    assert.equal(response.status, 200, 'synthetic plate ACK');
  };
  await pushPlate(0, 1, '晋A11111');
  await candidatePage.waitForFunction(() => document.querySelector('#workbench-plate')?.value === 'A11111');
  await pushPlate(1, 1, '晋A11111');
  await candidatePage.getByText(/识别候选 晋A11111.*入口相机.*出口相机/).waitFor();
  await pushPlate(1, 2, '晋A22222');
  await candidatePage.getByText('存在多个候选，请核对后选择').waitFor();
  assert.equal(await candidatePage.getByLabel('车牌号码').inputValue(), 'A11111');
  await candidatePage.getByRole('button', {name:/晋A22222/}).click();
  const confirmedResponse = candidatePage.waitForResponse(response => response.url().endsWith('/plate-confirmations'));
  await candidatePage.getByRole('button', {name:'确认车辆', exact:true}).click();
  assert.equal((await (await confirmedResponse).json()).code, 200, 'server validates selected event');
  await candidatePage.getByRole('button', {name:'释放操作权', exact:true}).click();
  await candidatePage.getByLabel('车牌号码').fill('A33333');
  await candidatePage.reload();
  await candidatePage.getByRole('button', {name:'确认车辆', exact:true}).waitFor();
  assert.equal(await candidatePage.getByLabel('车牌号码').inputValue(), 'A33333', '刷新保留人工修改的车牌');
  await candidatePage.close();
  console.log('browser: real metadata candidates, conflict selection and confirmation passed');

  // Use the actual workbench, server samples and confirmation dialogs for both directions.
  const settings = await admin.newPage();
  settings.setDefaultTimeout(8000);
  await settings.goto(mockUrl);
  await settings.locator('#target').waitFor();
  assert.equal(await settings.getByLabel('演示岗位',{exact:true}).count(),0);
  assert.equal(await settings.getByRole('button',{name:/重置/}).count(),0,'共享业务不能提供整库重置');
  assert.equal((await call('/api/weighing/tasks?keyword=browser-only-task')).total,0,'旧浏览器交易不能自动导入');
  console.log('browser: workbench window passed; connecting mock console');
  let checkedWave = false;
  const setWeight = async value => {
    await settings.locator('#target').fill(String(value));
    await settings.getByRole('button',{name:'模拟上磅',exact:true}).click();
    if (!checkedWave) {
      const weights = new Set(); const start = Date.now();
      while (Date.now() - start < 3000) { const state = await call('/api/weighing/scales/WB01/device'); if (state.online && !state.stable) weights.add(state.weight); await delay(250); }
      assert.ok(weights.size >= 3, '系统应收到一段变化的不稳定重量'); checkedWave = true;
    } else await settings.getByRole('button',{name:'恢复稳定',exact:true}).click();
    for(let n=0;n<40;n++){const state=await call('/api/weighing/scales/WB01/device');if(state.online&&state.stable&&Number(state.weight)===value)return;await delay(200);}
    throw Error('Agent weight did not become stable');
  };
  const openBusiness = async () => {
    const dialog = page.getByRole('dialog', { name: '查看运输资料', exact: true });
    if (!await dialog.isVisible()) await page.getByRole('button', { name: '查看完整资料', exact: true }).click();
    return dialog;
  };
  const closeBusiness = async () => {
    const dialog = page.getByRole('dialog', { name: '查看运输资料', exact: true });
    if (await dialog.isVisible()) await dialog.getByRole('button', { name: '关闭运输资料', exact: true }).click();
  };
  const setDirection = async direction => {
    await page.getByRole('radio', { name: direction === 'inbound' ? /入厂卸货/ : /出厂装货/ }).check();
  };
  const pickIn = async (scope, label, name, waitForSelected = true) => {
    const field = scope.getByRole('combobox', { name: `搜索${label}`, exact: true });
    await field.fill(name);
    await page.getByRole('option').filter({ hasText: name }).first().click();
    if (waitForSelected) await field.evaluate((input, expected) => { if (input.value !== expected) throw new Error(`选择后未显示 ${expected}`); }, name);
    await delay(300);
  };
  const pick = async (label, name) => pickIn(page, label, name);
  const locate = async plate => {
    await page.getByRole('textbox', { name: '车牌号码', exact: true }).fill(plate);
    await page.getByRole('button', { name: '确认车辆', exact: true }).click();
    await page.getByRole('heading', { name: /^(首磅|回磅)（(毛重|皮重)）$/ }).waitFor();
  };
  let expectAutomaticPrint = false;
  const reviewAndConfirm = async (stage, kind) => {
    const dialog = page.getByRole('dialog', { name: `核对${stage}（${kind}）`, exact: true });
    try {
      await dialog.waitFor({ timeout: 2500 });
    } catch {
      await page.getByRole('button', { name: `继续核对${stage}（${kind}）`, exact: true }).click();
      await dialog.waitFor();
    }
    await dialog.getByText('本次抓拍', { exact: true }).waitFor();
    if (stage === '回磅') {
      await dialog.getByText('预计净重（未出单）', { exact: true }).waitFor();
      await dialog.getByRole('button', { name: '下一步：核对最终重量', exact: true }).click();
    }
    await dialog.getByRole('button', { name: stage === '回磅' ? '确认回磅并出单' : `确认${stage}（${kind}）`, exact: true }).click();
    const completed = page.getByRole('dialog', { name: stage === '首磅' ? '首磅称重已办理完成' : '回磅已完成', exact: true });
    await completed.waitFor();
    for (const width of [1366, 390]) {
      await page.setViewportSize({ width, height: 768 });
      const box = await completed.boundingBox();
      assert.ok(box && box.width <= 520 && box.x >= 0 && box.x + box.width <= width, `${stage}完成弹窗应在 ${width}px 视口内保持紧凑`);
      const next = await completed.getByRole('button', { name: '开始办理下一辆', exact: true }).boundingBox();
      assert.ok(next && next.y + next.height <= 768, `${stage}完成弹窗操作应可见`);
    }
    await page.setViewportSize({ width: 1366, height: 768 });
    if (stage === '回磅') {
      await completed.getByRole('link', { name: /^F001-/ }).waitFor();
      if (expectAutomaticPrint) await completed.getByRole('button', { name: '补打', exact: true }).waitFor();
      else await completed.getByRole('button', { name: '打印本单', exact: true }).waitFor();
    } else {
      for (const label of ['任务号', `首磅${kind}`, '首磅时间']) await completed.getByText(label, { exact: true }).waitFor();
    }
    await completed.getByRole('button', { name: stage === '首磅' ? '留在当前页面' : '返回当前页面', exact: true }).click();
    await page.getByRole('heading', { name: stage === '首磅' ? '首磅已完成 · 等待回磅' : /^回磅已完成/ }).waitFor();
    const business = await openBusiness();
    assert.equal(await business.locator('input, select, textarea').count(), 0, '已有运输资料保持只读查看');
    await closeBusiness();
  };
  const waitEnabled = async locator => {
    for (let n = 0; n < 100; n += 1) { if (await locator.isEnabled()) return; await delay(100); }
    throw new Error('等待按钮可用超时');
  };
  const autoConfig = (await call('/api/system/config/page?page=1&pageSize=20&configKey=weighing.auto-print')).records.find(row => row.configKey === 'weighing.auto-print');
  assert.equal(autoConfig.configValue, 'false', '自动打印默认关闭');
  for (const [direction, plate, firstWeight, secondWeight] of [['inbound', '川A54321', 30, 10], ['outbound', '川A54322', 10, 30]]) {
    expectAutomaticPrint = direction === 'outbound';
    if (expectAutomaticPrint) await call(`/api/system/config/${autoConfig.id}`, 'PUT', { ...autoConfig, configValue: 'true' });
    await setWeight(firstWeight);
    await page.goto(`${web}/weighing/workbench?scale=WB01`);
    await locate(plate);
    await setDirection(direction);
    assert.equal(await page.locator('aside').count(), 0, '独立工作台不应显示后台侧栏');
    await page.waitForFunction(() => [...document.querySelectorAll('button')].some(button => button.textContent.trim() === '采集重量' && !button.disabled));
    const actionBox=await page.getByRole('button',{name:'采集重量',exact:true}).boundingBox();
    assert.ok(actionBox&&actionBox.y>=64&&actionBox.y+actionBox.height<=768,`称重主操作应在1366x768首屏可见: ${JSON.stringify(actionBox)}`);

    if (direction === 'inbound') {
      // Industrial workbench keeps device evidence genuine and all controls usable.
      const views = page.locator('.workbench-camera-grid');
      const secondaryView = views.getByRole('button', { name: '放大 出口相机' });
      await secondaryView.click();
      await views.locator('.is-main').getByText('出口相机', { exact: true }).waitFor();
      await views.getByRole('button', { name: '放大 入口相机' }).click();
      await views.locator('.is-main').getByText('入口相机', { exact: true }).waitFor();
      assert.equal(await views.getByRole('button', { name: /车头视角|车尾视角/ }).count(), 0, 'camera names are maintained by the Server module, not fixed front/rear');
      assert.equal(await page.getByText('尚未配置摄像头', { exact: true }).count(), 0, 'the workbench reflects the configured camera list');
      for (const [width, height] of [[1920, 1080], [1366, 768], [1024, 768], [768, 1024], [390, 844]]) {
        await page.setViewportSize({ width, height });
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `工作台在 ${width}px 下不能横向溢出`);
        if (width >= 1100) {
          const station = await page.locator('.weighing-station').boundingBox();
          assert.ok(station.y + station.height >= height - 12, '桌面设备区应铺满剩余高度');
          const lookup = await page.getByRole('button', { name: '确认车辆', exact: true }).boundingBox();
          const basic = await page.getByRole('tab', { name: '基本信息' }).boundingBox();
          assert.ok(basic.y >= lookup.y + lookup.height, '资料页签位于车辆确认下方');
          assert.ok((await page.locator('.plate-entry').boundingBox()).width <= 360, '车牌输入不应随面板拉长');
        }
        if (width === 390) await page.screenshot({ path: resolve(root, '.task/industrial-workbench-mobile.png'), fullPage: true });
        assert.equal(await page.locator('.weighing-business').count(), 0, '运输表单直接在工作台展示');
        const materialField = page.getByRole('combobox', { name: '搜索物料', exact: true });
        assert.equal(await materialField.count(), 1, '首磅物料直接在工作台选择');
        const materialBox = await materialField.boundingBox();
        assert.ok(materialBox.x >= 0 && materialBox.x + materialBox.width <= width, '工作台资料控件不横向溢出');
      }
      await page.setViewportSize({ width: 1366, height: 768 });
      await page.evaluate(() => scrollTo(0, 0));
      await page.screenshot({ path: resolve(root, '.task/industrial-workbench-desktop.png'), fullPage: true });
      console.log('browser: industrial camera controls and responsive layout passed');
    }

    const firstKind = direction === 'inbound' ? '毛重' : '皮重';
    const partyLabel = direction === 'inbound' ? '供货方' : '收货方';
    // 出厂方向先在工作台直接选择资料，再采集并直达核对。
    if (direction === 'outbound') {
      await pick('物料', '服务端冒烟高粱');
      await pick(partyLabel, '服务端个人供运人');
    }
    // 采集后直达核对；资料未齐时在核对窗口补齐，不再额外点击“开始核对”。
    await page.getByRole('button', { name: '采集重量', exact: true }).click();
    let firstReview = page.getByRole('dialog', { name: `核对首磅（${firstKind}）`, exact: true });
    await firstReview.waitFor();
    if (direction === 'inbound') {
      await firstReview.getByText(`还缺物料、${partyLabel}`, { exact: true }).waitFor();
      assert.equal(await firstReview.getByRole('button', { name: `确认首磅（${firstKind}）`, exact: true }).isDisabled(), true, '缺资料不能直接确认');
      // 关闭后重开保留冻结样本；补充信息在工作台页签内直接录入。
      await firstReview.getByRole('button', { name: '关闭核对', exact: true }).click();
      await page.getByRole('tab', { name: '补充信息（选填）' }).click();
      await page.getByLabel('司机姓名（选填）', { exact: true }).fill('工作台直接录入验证');
      await page.screenshot({ path: resolve(root, '.task/industrial-workbench-inline-business.png'), fullPage: true });
      await page.getByRole('button', { name: `继续核对首磅（${firstKind}）`, exact: true }).click();
      firstReview = page.getByRole('dialog', { name: `核对首磅（${firstKind}）`, exact: true });
      await firstReview.waitFor();
      await pickIn(firstReview, '物料', '服务端冒烟高粱', false);
      await firstReview.getByText('服务端冒烟高粱', { exact: false }).waitFor();
      await delay(500);
      await pickIn(firstReview, partyLabel, '服务端个人供运人', false);
      await firstReview.getByText(`还缺物料、${partyLabel}`, { exact: true }).waitFor({ state: 'detached' });
      await firstReview.getByText('工作台直接录入验证', { exact: false }).waitFor();
      await waitEnabled(firstReview.getByRole('button', { name: `确认首磅（${firstKind}）`, exact: true }));
      const sampleResponse = page.waitForResponse(response => response.url().endsWith('/api/weighing/samples') && response.request().method() === 'POST', { timeout: 25_000 });
      await firstReview.getByRole('button', { name: '关闭核对', exact: true }).click();
      await page.getByRole('button', { name: '重新采集重量', exact: true }).click();
      assert.equal((await (await sampleResponse).json()).data.expiresAt, null, '新采样不设置到期时间');
      firstReview = page.getByRole('dialog', { name: `核对首磅（${firstKind}）`, exact: true });
      await firstReview.waitFor();
      // A successful sample survives time, later vehicle movement and disconnect.
      await delay(31_000);
      await setWeight(29);
      await fetch(`${mockUrl}/api/control`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'disconnect' }) });
      await page.waitForFunction(() => document.body.textContent.includes('Agent 离线'));
      firstReview = page.getByRole('dialog', { name: `核对首磅（${firstKind}）`, exact: true });
      assert.equal(await firstReview.isVisible(), true, '设备变化后仍保留核对窗口');
      assert.equal(await firstReview.getByRole('button', { name: `确认首磅（${firstKind}）`, exact: true }).isEnabled(), true, '设备离线不阻止确认已采集结果');
      assert.equal(await firstReview.getByRole('alert').count(), 0, '设备变化不使成功采集失效');
      // Reopening must keep the sampled 30 t, even though live weight is now 29 t.
      await firstReview.getByRole('button', { name: '关闭核对', exact: true }).click();
      await page.getByText('设备离线，仍可核对本次采集', { exact: true }).waitFor();
      await page.getByRole('button', { name: `继续核对首磅（${firstKind}）`, exact: true }).click();
      firstReview = page.getByRole('dialog', { name: `核对首磅（${firstKind}）`, exact: true });
      assert.equal((await firstReview.locator('.review-weight').innerText()).replace(/\s+/g, ''), '30吨', '核对使用采集重量，不能使用实时读数');
      await page.route('**/api/weighing/scales/WB01/device-detail', route => route.abort(), { times: 1 });
      await delay(1000);
      assert.equal(await firstReview.getByRole('button', { name: `确认首磅（${firstKind}）`, exact: true }).isEnabled(), true, '状态查询失败不清除已采集结果');
      console.log('browser: frozen capture remains confirmable after weight change, disconnect and failed polling');
    } else {
      assert.equal(await firstReview.getByText(/还缺/).count(), 0, '工作台已选资料时核对不再提示缺项');
      await firstReview.getByText('本次抓拍', { exact: true }).waitFor();
    }
    let correctedIdentity;
    if (direction === 'inbound') {
      const current = (await call('/api/weighing/site-config'))[0];
      correctedIdentity = await call('/api/weighing/site-config', 'PUT', {...current, scaleCode: 'WB02'});
      assert.equal(correctedIdentity.scaleCode, 'WB02');
      assert.equal(await page.getByRole('dialog', {name: '核对首磅（毛重）', exact: true}).isVisible(), true, '改码后冻结采样仍待人工确认');
    }
    await reviewAndConfirm('首磅', direction === 'inbound' ? '毛重' : '皮重');
    if (correctedIdentity) await call('/api/weighing/site-config', 'PUT', {...correctedIdentity, scaleCode: 'WB01'});
    await page.getByRole('button', { name: '办理下一辆车', exact: true }).click();
    await fetch(`${mockUrl}/api/control`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'connect' }) });
    await setWeight(secondWeight);
    await page.reload();
    await locate(plate);
    await page.getByRole('button', { name: '采集重量', exact: true }).click();
    await reviewAndConfirm('回磅', direction === 'inbound' ? '皮重' : '毛重');
    const tasks = await call(`/api/weighing/tasks?keyword=${encodeURIComponent(plate)}`);
    assert.equal(tasks.total, 1);
    assert.equal(tasks.records[0].status, 'completed');
    const detail = await call(`/api/weighing/tasks/${tasks.records[0].id}`);
    assert.equal(detail.records.length, 2);
    const tickets = await call('/api/weighing/tickets?page=1&pageSize=500');
    const savedTicket = tickets.records.find(row => row.taskId === detail.id);
    assert.ok(savedTicket && savedTicket.mode === 'normal' && savedTicket.status === 'valid');
    assert.equal(Number(savedTicket.finalGross) - Number(savedTicket.finalTare), 20);
    assert.equal((await call(`/api/weighing/tickets/${savedTicket.id}/print-attempts`)).length, expectAutomaticPrint ? 1 : 0, '回磅后按配置最多自动打印一次');
    await page.getByRole('button', { name: '办理下一辆车', exact: true }).click();
  }


  await call(`/api/system/config/${autoConfig.id}`, 'PUT', { ...autoConfig, configValue: 'false' });
  expectAutomaticPrint = false;
  console.log('browser: both weighing directions passed');
  const inboundTask = (await call(`/api/weighing/tasks?keyword=${encodeURIComponent('川A54321')}`)).records[0];
  const inboundTicket = (await call(`/api/weighing/tickets?taskId=${inboundTask.id}`)).records[0];
  await page.goto(`${web}/weighing/tickets/${inboundTicket.id}`);
  await page.getByRole('button', { name: '作废单据', exact: true }).click();
  const voidDialog = page.getByRole('dialog', { name: '作废单据', exact: true });
  await voidDialog.locator('#ticket-operation-reason').fill('浏览器验证作废更正');
  await voidDialog.getByRole('button', { name: '确认作废', exact: true }).click();
  await page.getByRole('button', { name: '关联更正重开', exact: true }).click();
  const reopenDialog = page.getByRole('dialog', { name: '关联更正重开', exact: true });
  await reopenDialog.getByRole('checkbox', { name: '更正毛重或皮重', exact: true }).check();
  await reopenDialog.locator('#correction-gross').fill('31');
  await reopenDialog.locator('#correction-tare').fill('11');
  await reopenDialog.getByLabel('更正原因').fill('人工最终值更正');
  await reopenDialog.getByRole('button', { name: '核对更正', exact: true }).click();
  const basisDialog = page.getByRole('dialog', { name: '核对并确认更正重开', exact: true });
  await basisDialog.getByRole('button', { name: '确认两磅有效并出单', exact: true }).click();
  await page.waitForURL(url => url.pathname.startsWith('/weighing/tickets/') && !url.pathname.endsWith(`/${inboundTicket.id}`));
  const versions = (await call(`/api/weighing/tickets?taskId=${inboundTask.id}&pageSize=500`)).records;
  assert.equal(versions.length, 2);
  assert.equal(versions.filter(row => row.status === 'valid').length, 1);
  assert.equal(versions.find(row => row.id === inboundTicket.id).finalGross, '30');
  assert.equal(versions.find(row => row.status === 'valid').finalGross, '31');


  await page.goto(`${web}/weighing/originals`);
  await page.getByRole('cell', { name: '川A54321', exact: false }).waitFor();
  await page.getByLabel('车牌或编号', { exact: true }).fill('川A54321');
  await page.getByText(/筛选 1 趟；关联有效单 1 趟，原始净重合计 20 吨/).waitFor();
  const downloadReady = page.waitForEvent('download');
  await page.getByRole('button', { name: '导出明细 CSV', exact: true }).click();
  const download = await downloadReady;
  const csvText = await readFile(await download.path(), 'utf8');
  assert.match(csvText, /川A54321/);
  assert.doesNotMatch(csvText, /川A54322/);
  await page.goto(`${web}/weighing/tickets`);
  await page.getByText(/筛选 3 张；当前有效 2 趟，最终净重合计 40 吨/).waitFor();
  const currentTicket = (await call(`/api/weighing/tickets?taskId=${inboundTask.id}&status=valid`)).records[0];
  await page.goto(`${web}/weighing/tickets/${currentTicket.id}`);
  const details = page.locator('details').filter({ hasText: '展开原始依据、调整与历史记录' });
  assert.equal(await details.evaluate(element => element.open), false);
  const attemptsBeforePreview = await call(`/api/weighing/tickets/${currentTicket.id}/print-attempts`);
  await page.getByRole('link', { name: '打印预览', exact: true }).click();
  const sheet = page.getByRole('article', { name: '精简过磅单' });
  await sheet.getByText('毛重（吨）：', { exact: true }).waitFor();
  assert.equal(await sheet.locator('img').count(), 0);
  assert.doesNotMatch(await sheet.innerText(), /原始|调整|联系电话|承运方/);
  assert.match(await sheet.innerText(), /司机签字/);
  assert.equal((await call(`/api/weighing/tickets/${currentTicket.id}/print-attempts`)).length, attemptsBeforePreview.length, '查看或预览不发起打印');
  const paperSize = await sheet.evaluate(element => ({ width: element.getBoundingClientRect().width, height: element.getBoundingClientRect().height }));
  assert.ok(Math.abs(paperSize.width - 241 * 96 / 25.4) < 1);
  assert.ok(Math.abs(paperSize.height - 93 * 96 / 25.4) < 1, '常规内容适配三等分纸张');
  await page.getByRole('link', { name: '返回单据详情', exact: true }).click();
  await page.getByRole('button', { name: '打印本单', exact: true }).click();
  assert.equal(new URL(page.url()).pathname, `/weighing/tickets/${currentTicket.id}`, '详情直接打印，无需预览');
  let firstPrint;
  for (let n = 0; n < 40 && !firstPrint; n += 1) {
    const attempts = await call(`/api/weighing/tickets/${currentTicket.id}/print-attempts`);
    if (attempts.length > attemptsBeforePreview.length) firstPrint = attempts.at(-1);
    else await delay(100);
  }
  assert.ok(firstPrint, '打印尝试必须在派发前登记');
  const unknownPrint = await call(`/api/weighing/tickets/${currentTicket.id}`);
  assert.equal(unknownPrint.printStatus, 'unknown');
  assert.equal(unknownPrint.reprintCount, 0);
  let mockPrints = [];
  for (let n = 0; n < 40; n += 1) {
    mockPrints = (await (await fetch(`${mockUrl}/api/state`)).json()).prints ?? [];
    if (mockPrints.some(row => row.attemptId === firstPrint.id)) break;
    await delay(100);
  }
  assert.ok(mockPrints.some(row => row.attemptId === firstPrint.id), 'Agent 必须收到已登记的同一打印尝试');
  assert.deepEqual(mockPrints.find(row => row.attemptId === firstPrint.id).ticket.printSheet, unknownPrint.printSheet, 'Agent 与 Web 使用同一份精简字段');
  await settings.locator('.paper-sheet').first().waitFor();
  await page.getByRole('status').filter({ hasText: '待核实' }).waitFor();
  assert.equal((await call(`/api/weighing/tickets/${currentTicket.id}/print-attempts`)).length, attemptsBeforePreview.length + 1, '等待设备回执时不发起补打');
  await page.getByRole('button', { name: '补打', exact: true }).click();
  const reprintDialog = page.getByRole('dialog', { name: '确认补打', exact: true });
  await reprintDialog.getByText(/可能重复出纸/).waitFor();
  await reprintDialog.getByRole('button', { name: '确认补打', exact: true }).click();
  let secondPrint;
  for (let n = 0; n < 40 && !secondPrint; n += 1) {
    const attempts = await call(`/api/weighing/tickets/${currentTicket.id}/print-attempts`);
    if (attempts.length > attemptsBeforePreview.length + 1) secondPrint = attempts.at(-1);
    else await delay(100);
  }
  assert.ok(secondPrint, '补打尝试必须在派发前登记');
  assert.equal(secondPrint.intent, 'reprint');
  assert.equal(secondPrint.reason, '操作员直接补打');
  const attemptsAfterReprint = await call(`/api/weighing/tickets/${currentTicket.id}/print-attempts`);
  assert.ok(attemptsAfterReprint.find(row => row.id === firstPrint.id)?.closedAt, '直接补打时自动关闭上次未决尝试，不伪造已出纸');
  const reprinted = await call(`/api/weighing/tickets/${currentTicket.id}`);
  assert.equal(reprinted.reprintCount, 1);
  assert.equal(reprinted.printStatus, 'unknown');
  assert.equal(reprinted.finalGross, '31');
  assert.ok(reprinted.printSheet.marks.includes('补打第1次'));
  await page.getByRole('link', { name: '打印预览', exact: true }).click();
  await page.getByRole('article', { name: '精简过磅单' }).getByText('补打第1次', { exact: true }).waitFor();
  // Device results flow back through WSS and update the ordinary system preview.
  // The mock lists newest prints first; report the reprint attempt explicitly
  // instead of relying on DOM order.
  for (let n = 0; n < 40; n += 1) {
    const rows = (await (await fetch(`${mockUrl}/api/state`)).json()).prints ?? [];
    if (rows.some(row => row.attemptId === secondPrint.id)) break;
    await delay(100);
  }
  await settings.locator('.print').filter({ hasText: `打印尝试 #${secondPrint.id}` }).getByRole('button', { name: '回报成功', exact: true }).click();
  for(let n=0;n<30;n++){if((await call(`/api/weighing/tickets/${currentTicket.id}`)).printStatus==='printed')break;await delay(100);}
  const finalPrintStatus=(await call(`/api/weighing/tickets/${currentTicket.id}`)).printStatus;
  if (finalPrintStatus !== 'printed') { const st=await (await fetch(`${mockUrl}/api/state`)).json(); console.error('MOCK_PRINTS='+JSON.stringify((st.prints||[]).map(r=>({a:r.attemptId,s:r.status})))); console.error('TICKET_PRINT='+JSON.stringify(await call(`/api/weighing/tickets/${currentTicket.id}/print-attempts`))); }
  assert.equal(finalPrintStatus,'printed');
  await page.getByRole('status').filter({ hasText: /^已打印/ }).waitFor();
  const reprintAfterPrinted = page.getByRole('button', { name: '补打', exact: true });
  assert.equal(await reprintAfterPrinted.isEnabled(), true, '已打印后仍可直接补打');
  await reprintAfterPrinted.click();
  const printedReprintDialog = page.getByRole('dialog', { name: '确认补打', exact: true });
  await printedReprintDialog.waitFor();
  await printedReprintDialog.getByRole('button', { name: '取消', exact: true }).click();
  console.log('browser: initial print, unknown status polling, direct reprint, and device result passed');



  // An unknown successful response survives reload and is resolved without a new submission.
  await page.route('**/api/weighing/tasks/first-confirmation', async route => { await route.fetch(); await route.abort('failed'); }, {times:1});
  await setWeight(25);
  await page.goto(`${web}/weighing/workbench?scale=WB01`);
  await locate('川A54323');
  await pick('物料', '服务端冒烟高粱'); await pick('供货方', '服务端个人供运人');
  await page.getByRole('button', { name: '采集重量', exact: true }).click();
  await page.getByRole('dialog', { name: '核对首磅（毛重）', exact: true }).getByRole('button', { name: '确认首磅（毛重）', exact: true }).click();
  await page.getByRole('heading', { name: '提交结果待核实', exact: true }).waitFor();
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.getByRole('button', { name: '查询上次提交结果', exact: true }).click();
  await page.getByRole('dialog', { name: '首磅称重已办理完成', exact: true }).getByRole('button', { name: '留在当前页面' }).click();
  await page.getByRole('heading', { name: '首磅已完成 · 等待回磅', exact: true }).waitFor();
  const recovered = (await call(`/api/weighing/tasks?keyword=${encodeURIComponent('川A54323')}`)).records;
  assert.equal(recovered.length, 1);
  assert.equal((await call(`/api/weighing/tasks/${recovered[0].id}`)).records.length, 1);
  await page.getByRole('button', { name: '办理下一辆车', exact: true }).click();
  // A missing result remains pending; only explicit replay of the same request may execute it.
  await page.route('**/api/weighing/tasks/first-confirmation', route => route.abort('failed'), {times:1});
  await page.reload(); await locate('川A54324');
  await pick('物料', '服务端冒烟高粱'); await pick('供货方', '服务端个人供运人');
  await page.getByRole('button', { name: '采集重量', exact: true }).click();
  await page.getByRole('dialog', { name: '核对首磅（毛重）', exact: true }).getByRole('button', { name: '确认首磅（毛重）', exact: true }).click();
  await page.getByRole('heading', { name: '提交结果待核实', exact: true }).waitFor();
  await page.getByRole('button', { name: '查询上次提交结果', exact: true }).click();
  await page.getByText(/尚未查到已提交结果，可能仍在处理/).waitFor();
  assert.equal((await call(`/api/weighing/tasks?keyword=${encodeURIComponent('川A54324')}`)).total, 0);
  await page.getByRole('button', { name: '按原请求重试', exact: true }).click();
  await page.getByRole('dialog', { name: '首磅称重已办理完成', exact: true }).getByRole('button', { name: '留在当前页面' }).click();
  await page.getByRole('heading', { name: '首磅已完成 · 等待回磅', exact: true }).waitFor();
  assert.equal((await call(`/api/weighing/tasks?keyword=${encodeURIComponent('川A54324')}`)).total, 1);
  await page.getByRole('button', { name: '办理下一辆车', exact: true }).click();

  // Preserve the invalid-original and responsive-dialog regression checks against real server data.
  await setWeight(5);
  await page.goto(`${web}/weighing/workbench?scale=WB01`); await locate('川A54327');
  await pick('物料','服务端冒烟高粱'); await pick('供货方','服务端个人供运人');
  await page.getByRole('button',{name:'采集重量',exact:true}).click();
  await reviewAndConfirm('首磅','毛重');
  await page.getByRole('button',{name:'办理下一辆车',exact:true}).click();
  await locate('川A54327');
  await page.getByRole('button',{name:'采集重量',exact:true}).click();
  let invalidDialog=page.getByRole('dialog',{name:'核对回磅（皮重）',exact:true});
  await invalidDialog.waitFor();
  const contextRegion=invalidDialog.getByRole('region',{name:'本趟运输核对依据',exact:true});
  assert.equal(await contextRegion.count(),1);
  await invalidDialog.getByRole('button',{name:'下一步：核对最终重量',exact:true}).click();
  const weightRegion=invalidDialog.getByRole('region',{name:'净重调整',exact:true});
  await weightRegion.waitFor();
  await invalidDialog.getByLabel('扣减重量（吨）',{exact:true}).fill('0.5');
  await invalidDialog.getByLabel('第 1 项扣减原因',{exact:true}).selectOption('WATER');
  assert.equal(await invalidDialog.getByRole('button',{name:'确认回磅并出单',exact:true}).isDisabled(),true);
  assert.match(await invalidDialog.getByRole('alert').last().innerText(),/无法出单：.*请返回.*重新采集/);
  assert.ok((await invalidDialog.boundingBox()).width>=1000);
  await page.setViewportSize({width:390,height:844});
  assert.equal(await invalidDialog.evaluate(el=>el.scrollWidth<=el.clientWidth),true);
  assert.equal(await weightRegion.isVisible(),true);
  const confirmBox=await invalidDialog.getByRole('button',{name:'确认回磅并出单',exact:true}).boundingBox();
  assert.ok(confirmBox.y>=0&&confirmBox.y+confirmBox.height<=844);
  await page.setViewportSize({width:1366,height:768});
  await invalidDialog.getByRole('button',{name:'上一步',exact:true}).click();
  await invalidDialog.getByRole('button',{name:'不一致，返回修改',exact:true}).click();
  await page.getByRole('dialog', { name: '放弃已填写的扣减内容？' }).getByRole('button', { name: '放弃并退出' }).click();
  await setWeight(1.2);
  // Live changes preserve the old sample; replacing it is now explicit.
  await page.getByRole('button',{name:'重新采集重量',exact:true}).click();
  invalidDialog=page.getByRole('dialog',{name:'核对回磅（皮重）',exact:true});
  await invalidDialog.waitFor();
  await invalidDialog.getByRole('button',{name:'下一步：核对最终重量',exact:true}).click();
  await invalidDialog.getByLabel('扣减重量（吨）',{exact:true}).fill('-0.5');
  assert.match(await invalidDialog.getByRole('alert').last().innerText(),/只能扣减/);
  await invalidDialog.getByLabel('扣减重量（吨）',{exact:true}).fill('0.3');
  await invalidDialog.getByLabel('第 1 项扣减原因',{exact:true}).selectOption('OTHER');
  await invalidDialog.getByLabel('补充说明（选填）',{exact:true}).fill('雨水浸湿');
  await invalidDialog.getByLabel('扣减合计').getByText('3.5 吨', { exact: true }).waitFor();
  await invalidDialog.getByRole('button',{name:'确认回磅并出单',exact:true}).click();
  await page.getByRole('dialog', { name: '回磅已完成', exact: true }).getByRole('button', { name: '返回当前页面' }).click();
  await page.getByRole('heading',{name:/^回磅已完成/,exact:true}).waitFor();
  const correctedTask=(await call(`/api/weighing/tasks?keyword=${encodeURIComponent('川A54327')}`)).records[0];
  const correctedTicket=(await call(`/api/weighing/tickets?taskId=${correctedTask.id}`)).records[0];
  assert.deepEqual([correctedTicket.finalGross,correctedTicket.finalTare,correctedTicket.finalNet,correctedTicket.netAdjustment],['5','1.2','3.5','0.3']);
  assert.equal(correctedTicket.netAdjustmentCategoryName,'其他');
  assert.equal(correctedTicket.adjustmentRemark,'雨水浸湿');
  assert.deepEqual((await call(`/api/weighing/tasks/${correctedTask.id}`)).records.map(row=>row.weight),['5','1.2']);
  await page.getByRole('button',{name:'办理下一辆车',exact:true}).click();

  // Agent recognition candidates still need manual confirmation.
  await settings.locator('#plate').fill('苏AD12346');
  await settings.getByRole('button',{name:'发送识别候选',exact:true}).click();
  await page.goto(`${web}/weighing/workbench?scale=WB01`);
  await page.getByText(/识别候选 苏AD12346/).waitFor();
  assert.equal(await page.getByRole('button',{name:'采集重量',exact:true}).isDisabled(),true);
  await page.getByRole('textbox',{name:'车牌号码',exact:true}).fill('苏ad12345');
  assert.equal(await page.getByRole('textbox',{name:'车牌号码',exact:true}).inputValue(),'AD12345');
  assert.ok(await page.getByRole('textbox',{name:'车牌号码',exact:true}).evaluate(el => el.scrollWidth <= el.clientWidth && el.scrollLeft === 0), '新能源七位后缀应完整显示，无需横向滚动');
  await page.getByRole('button',{name:'确认车辆',exact:true}).click();
  await setDirection('outbound');
  await pick('物料','服务端冒烟高粱'); await pick('收货方','服务端个人供运人');
  await page.getByRole('button',{name:'采集重量',exact:true}).click();
  const recognitionReview = page.getByRole('dialog',{name:'核对首磅（皮重）',exact:true});
  await recognitionReview.waitFor();
  await recognitionReview.getByRole('button',{name:'关闭核对',exact:true}).click();
  for(const label of ['视频优先','标准']) await page.getByRole('button',{name:label,exact:true}).click();
  const enlargeCapture = page.getByRole('button',{name:/放大抓拍/}).first();
  await enlargeCapture.click();
  await page.getByRole('dialog',{name:'抓拍图片预览',exact:true}).getByRole('button',{name:'关闭图片预览'}).click();
  assert.equal(await enlargeCapture.evaluate(el=>el===document.activeElement),true);
  await reviewAndConfirm('首磅','皮重');
  const recognitionTask=(await call(`/api/weighing/tasks?keyword=${encodeURIComponent('苏AD12345')}`)).records[0];
  const recognitionRecord=(await call(`/api/weighing/tasks/${recognitionTask.id}`)).records[0];
  assert.equal(recognitionRecord.plateEvidence.candidate,'苏AD12346');
  assert.equal(recognitionRecord.plateEvidence.confirmedPlate,'苏AD12345');
  assert.equal(recognitionRecord.plateEvidence.source,'agent');
  await page.getByRole('button',{name:'办理下一辆车',exact:true}).click();

  await call('/api/system/user', 'POST', { username: 'master-reader', nickname: '只读操作员', status: 1 });
  const users = await call('/api/system/user/page?page=1&pageSize=500');
  const user = users.records.find(row => row.username === 'master-reader');
  const roles = await call('/api/system/role/options');
  const role = roles.find(row => row.roleCode === 'WEIGHING_OPERATOR');
  assert.ok(user && role);
  await call(`/api/system/user/${user.id}/roles`, 'PUT', { roleIds: [role.id] });
  await page.goto(`${web}/system/user`);
  await page.getByRole('row').filter({hasText:'master-reader'}).getByRole('button',{name:'本厂授权',exact:true}).click();
  const siteDialog=page.getByRole('dialog',{name:'本厂授权',exact:true});
  await siteDialog.getByLabel('本厂授权范围',{exact:true}).selectOption('operate');
  await siteDialog.getByRole('button',{name:'保存',exact:true}).click();
  await siteDialog.waitFor({state:'hidden'});
  assert.deepEqual((await call(`/api/weighing/users/${user.id}/sites`)).map(({siteCode,canOperate})=>({siteCode,canOperate})),[{siteCode:'F001',canOperate:1}]);
  const reader = await browser.newContext();
  const readerPage = await reader.newPage();
  await login(readerPage, 'master-reader');
  await readerPage.goto(`${web}/weighing/sites`);
  await readerPage.waitForURL('**/weighing/tasks');
  await readerPage.locator('header').getByRole('link',{name:'称重工作台',exact:true}).waitFor();
  assert.equal(await readerPage.getByText('新增厂区',{exact:true}).count(),0);
  assert.equal(await readerPage.getByRole('button',{name:'踢出 Agent',exact:true}).count(),0);
  await readerPage.goto(`${web}/weighing/materials`);
  await readerPage.getByRole('link', { name: '服务端冒烟高粱', exact: true }).waitFor();
  assert.equal(await readerPage.getByRole('link', { name: '新增物料', exact: true }).count(), 0);
  await readerPage.getByText('资料为只读。需要维护时请联系管理员授权。', { exact: true }).waitFor();
  const denied = await readerPage.evaluate(async endpoint => {
    const auth = JSON.parse(localStorage.getItem('react-admin-auth'));
    const response = await fetch(`${endpoint}/api/weighing/materials`, { method: 'POST', headers: { Authorization: auth.token, 'Content-Type': 'application/json' }, body: JSON.stringify({ name: '越权新增' }) });
    return response.status;
  }, api);
  assert.equal(denied, 403);

  // A second real account must acquire/take over the same server lease; stale confirmation cannot succeed.
  await setWeight(30);
  await page.goto(`${web}/weighing/workbench?scale=WB01`); await locate('川A54325');
  await pick('物料','服务端冒烟高粱'); await pick('供货方','服务端个人供运人');
  await page.getByRole('button',{name:'采集重量',exact:true}).click();
  await readerPage.goto(`${web}/weighing/workbench?scale=WB01`);
  assert.equal(await readerPage.getByRole('button',{name:'采集重量',exact:true}).isDisabled(),true,'其他账号持有会话时必须禁用采集');
  await readerPage.getByRole('button',{name:'接管操作权',exact:true}).click();
  const takeoverReason = readerPage.locator('#takeover-reason');
  assert.match(await takeoverReason.inputValue(), /^现场需要接管称重台（操作人：/);
  assert.equal(await readerPage.getByRole('button',{name:'确认接管',exact:true}).isDisabled(),false,'默认接管原因应可直接提交');
  await takeoverReason.fill('');
  assert.equal(await readerPage.getByRole('button',{name:'确认接管',exact:true}).isDisabled(),true,'接管原因必填');
  await readerPage.locator('#takeover-reason').fill('现场操作员接管验证');
  await readerPage.getByRole('button',{name:'确认接管',exact:true}).click();
  await readerPage.getByText('当前地磅已由本会话接管。',{exact:true}).waitFor();
  const takenOverReview = page.getByRole('dialog',{name:'核对首磅（毛重）',exact:true});
  await takenOverReview.getByRole('alert').waitFor({ timeout: 20_000 });
  assert.equal(await takenOverReview.isVisible(), true, '操作权变化后保留原核对内容');
  assert.equal(await takenOverReview.getByRole('button',{name:'确认首磅（毛重）',exact:true}).isDisabled(), true, '操作权变化后禁止提交旧采样');
  assert.equal((await call(`/api/weighing/tasks?keyword=${encodeURIComponent('川A54325')}`)).total,0);
  await readerPage.getByRole('button',{name:'释放操作权',exact:true}).click();

  const deviceBeforeKick=await call('/api/weighing/scales/WB01/device-detail');
  await call('/api/weighing/scales/WB01/agent/kick','POST',{connectionId:deviceBeforeKick.connectionId});
  for(let n=0;n<100&&mock.exitCode===null;n++)await delay(100);
  assert.equal(mock.exitCode,0,`收到 kick 后真实 mock 进程应正常退出，不自动重连；exit=${mock.exitCode} output=${mock.output?.slice(-400)}`);
  assert.equal((await call('/api/weighing/scales/WB01/device')).online,false);
  console.log('browser: local entry, reused workbench window, scoped user access and kick process exit passed');
  assert.deepEqual(errors, []);
  console.log('Server-backed business loop: persistence, permissions, both weighing directions, capture before business data, immutable ticket versions, correction/reopen, server lists/CSV, Agent printing, manual feedback, invalid original recovery, responsive layout, direct Server camera capture, recognition evidence and real account takeover passed.');
} catch (error) {
  if(page){console.error('browser failure:',page.url(),await page.locator('body').innerText().catch(()=>''), workflowResponses);await page.screenshot({path:resolve(root,'.task/agent-mock-browser-failure.png'),fullPage:true}).catch(()=>{});}
  throw error;
} finally {
  clearTimeout(deadline);
  await browser?.close();
  await new Promise(ok => cameraServer ? cameraServer.close(ok) : ok());
  if (process.env.DEBUG_SMOKE) { const fs = await import('node:fs'); children.forEach((child, i) => fs.writeFileSync(`${root}/.task/smoke-child-${i}.log`, child.output || '')); }
  for (const child of children) { try { if(child.exitCode===null) process.kill(-child.pid, 'SIGTERM'); } catch { /* Already exited. */ } }
  await delay(150);
  await postgres?.close();
  await rm(directory, { recursive: true, force: true });
}
