// Run via TestMilestoneDetailNavigationBrowser; no live services or writes.
const assert = require('node:assert/strict');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const [parentURL, taskTitle] = process.argv.slice(2);
const region = '#krill-milestone-detail';
const delivery = '#milestone-view-delivery';
const overview = '#milestone-view-overview';
const parentName = 'M13 Milestones table';
const children = ['P0 Console reads', 'P2b Task detail'];
const data = (name) => `[data-krill="${name}"]`;

async function tabTo(page, locator) {
  await locator.waitFor({ state: 'visible' });
  for (let n = 0; n < 150; n++) {
    if (await locator.evaluate((el) => el === el.ownerDocument.activeElement)) {
      assert(await locator.evaluate((el) => el.matches(':focus-visible')), 'keyboard focus must be visible');
      return;
    }
    await page.keyboard.press('Tab');
  }
  assert.fail(`Not keyboard reachable: ${locator}`);
}

async function enter(page, locator) {
  await tabTo(page, locator);
  await page.keyboard.press('Enter');
}

async function follow(page, link) {
  const url = new URL(await link.getAttribute('href'), page.url()).href;
  await enter(page, link);
  await page.waitForURL(url);
  return url;
}

async function selected(page, tab) {
  await page.locator(`${region} ${tab}[aria-current="true"]`).waitFor();
  assert.equal(await page.locator(region).count(), 1);
  assert.equal(await page.locator(data('milestone-delivery-card')).count(), Number(tab === delivery));
}

async function check(browser, width, theme, js) {
  const context = await browser.newContext({ viewport: { width, height: 900 }, javaScriptEnabled: js });
  if (js) await context.addInitScript((theme) => localStorage.setItem('htmxui-theme', theme), theme);
  const page = await context.newPage();
  page.setDefaultTimeout(7000);
  try {
    await page.goto(parentURL);
    if (js) {
      await page.waitForFunction((theme) => document.documentElement.dataset.theme === theme && !!window.htmx, theme);
    }
    assert.equal(await page.locator('h1').textContent(), parentName);
    assert(await page.locator(`${data('milestone-open-tasks')}.btn-primary`).isVisible());
    assert.equal(await page.locator(`${data('milestone-detail-header')} .btn-primary`).count(), 1);
    for (const name of children) {
      await follow(page, page.getByRole('link', { name, exact: true }));
      assert.equal(await page.locator('h1').textContent(), name);
      await selected(page, overview);
      await follow(page, page.getByRole('link', { name: parentName, exact: true }));
      assert.equal(page.url(), parentURL);
    }

    const childURL = await follow(page, page.getByRole('link', { name: children[1], exact: true }));
    const deliveryURL = `${childURL}?tab=delivery`;
    let release;
    const hold = new Promise((resolve) => { release = resolve; });
    const delay = async (route) => { if (js) await hold; await route.continue(); };
    await page.route(deliveryURL, delay);
    const request = page.waitForRequest(deliveryURL);
    await enter(page, page.locator(delivery));
    try {
      assert.equal((await request).headers()['hx-request'], js ? 'true' : undefined);
      if (js) {
        await page.locator(`${delivery}.htmx-request .loading`).waitFor({ state: 'visible' });
        assert(!(await page.locator(`${overview} .loading`).isVisible()));
      }
    } finally {
      release();
    }
    await page.waitForURL(deliveryURL);
    await selected(page, delivery);
    await page.unroute(deliveryURL, delay);
    await page.reload();
    await selected(page, delivery);
    const shared = await context.newPage();
    await shared.goto(page.url());
    await selected(shared, delivery);
    await shared.close();
    await page.goBack();
    await page.waitForURL(childURL);
    await selected(page, overview);
    await follow(page, page.locator(delivery));
    await selected(page, delivery);
    await follow(page, page.locator(`${data('milestone-properties')} a[href*="/status-history"]`));
    assert.equal(page.url(), `${childURL}/status-history?tab=delivery`);
    await follow(page, page.locator(data('status-history-back')));
    await selected(page, delivery);

    const fromChild = await follow(page, page.getByRole('link', { name: parentName, exact: true }));
    assert.equal(fromChild, `${parentURL}?tab=delivery`);
    await selected(page, delivery);
    for (const [detailURL, scope] of [[fromChild, 'milestone'], [deliveryURL, 'milepebble']]) {
      await page.goto(detailURL);
      for (const [action, path] of [['milestone-open-tasks', '/tasks'], ['milestone-board-link', '/board']]) {
        const url = new URL(await follow(page, page.locator(data(action))));
        assert(url.pathname.endsWith(path));
        assert.equal(url.searchParams.get('scope'), scope);
        assert.equal(url.searchParams.get('container_id'), new URL(detailURL).pathname.split('/').at(-1));
        const task = page.getByRole('link', { name: taskTitle, exact: true });
        await task.waitFor();
        if (scope === 'milepebble' && path === '/tasks') {
          await follow(page, task);
          assert.equal(await page.locator('h1').textContent(), taskTitle);
          const requeue = page.getByRole('button', { name: 'Requeue', exact: true });
          await enter(page, requeue);
          const popover = page.locator(`${data('reason-popover')}:popover-open`);
          await popover.getByRole('button', { name: 'Requeue', exact: true }).waitFor();
          await enter(page, popover.getByRole('button', { name: 'Close', exact: true }));
          await popover.waitFor({ state: 'hidden' });
          await page.goBack();
        }
        await page.goBack();
        await selected(page, delivery);
      }
    }
    console.log(`PASS ${width}px ${theme} scripts=${js}`);
  } catch (err) {
    throw new Error(`${width}px ${theme} scripts=${js} at ${page.url()}`, { cause: err });
  } finally {
    await context.close();
  }
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || undefined });
  try {
    for (const width of [390, 1440]) {
      for (const theme of ['light', 'night', 'oled']) await check(browser, width, theme, true);
      await check(browser, width, 'default', false);
    }
  } finally {
    await browser.close();
  }
})().catch((error) => { console.error(error); process.exitCode = 1; });
