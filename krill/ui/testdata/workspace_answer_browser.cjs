// Driven by TestWorkspaceAnswerBrowser against its isolated loopback fixture.
const assert = require('node:assert/strict');
const { chromium } = require('playwright');

const url = process.env.ANSWER_URL;
const theme = process.env.ANSWER_THEME;
const width = Number(process.env.ANSWER_WIDTH);
const js = process.env.ANSWER_JS === 'true';
const mode = process.env.ANSWER_MODE;
const question = '[data-krill="open-question-row"] input[name="resolve"]';
const draft = 'Checked by keyboard in a local fixture.';

async function keyboardFocus(page, selector) {
  for (let i = 0; i < 100; i++) {
    if (await page.locator(`${selector}:focus-visible`).count()) {
      const visible = await page.locator(`${selector}:focus-visible`).evaluate(el => {
        const style = getComputedStyle(el);
        return (style.outlineStyle !== 'none' && parseFloat(style.outlineWidth) > 0) || style.boxShadow !== 'none';
      });
      assert(visible, `${selector} needs a visible focus indicator`);
      return;
    }
    await page.keyboard.press('Tab');
  }
  throw new Error(`Tab did not reach ${selector}`);
}

async function main() {
  const browser = await chromium.launch({
    executablePath: process.env.KRILL_CHROME || '/usr/bin/google-chrome',
    args: ['--no-sandbox'],
  });
  try {
    const context = await browser.newContext({ javaScriptEnabled: js, ignoreHTTPSErrors: true, viewport: { width, height: 900 } });
    await context.addCookies([{ name: process.env.ANSWER_COOKIE_NAME, value: process.env.ANSWER_COOKIE_VALUE, url }]);
    if (js) {
      await context.addInitScript(theme => localStorage.setItem('htmxui-theme', theme), theme);
    } else {
      // Apply the chosen theme to server markup without enabling scripts in the no-JS fixture.
      await context.route(requestURL => requestURL.href.startsWith(url), async route => {
        if (!route.request().isNavigationRequest()) return route.continue();
        const response = await route.fetch({ maxRedirects: 0 });
        if (response.status() !== 200) return route.fulfill({ response });
        const body = (await response.text()).replace(/(<html\b[^>]*?)(?: data-theme="[^"]*")?>/, `$1 data-theme="${theme}">`);
        await route.fulfill({ response, body });
      });
    }
    const page = await context.newPage();
    page.setDefaultTimeout(7000);
    const assetFailures = [];
    page.on('requestfailed', req => { if (!req.url().startsWith(url)) assetFailures.push(`${req.url()}: ${req.failure()?.errorText}`); });
    await page.goto(url);
    if (js) {
      assert(await page.evaluate(() => Boolean(window.htmx)), `pinned htmx did not load: ${assetFailures.join('; ')}`);
    }
    assert.equal(await page.locator('html').getAttribute('data-theme'), theme);
    await page.locator('#design-session-round h1').waitFor();
    const history = page.locator('[data-krill="revision-event-timeline"]');
    const questions = page.getByRole('heading', { name: 'Open questions', exact: true });
    assert((await questions.boundingBox()).y < (await history.boundingBox()).y, 'active questions should precede the long history');
    if (mode === 'reader') {
      assert.equal(await page.locator(question).count(), 0);
      assert.equal(await page.locator('#follow-up').count(), 0);
      return;
    }
    assert.equal(await page.locator('#design-session-round .btn-primary').count(), 1);
    const send = page.locator('#send-follow-up');
    await keyboardFocus(page, '#follow-up');
    await page.keyboard.type(draft);
    const tick = `${question}[value="q-flag-store"]`;
    await keyboardFocus(page, tick);
    const label = await page.locator(tick).evaluate(el => el.labels[0].innerText);
    assert(label.trim(), 'the selectable question needs a human-readable label');
    await page.keyboard.press('Space');
    assert(await page.locator(tick).isChecked());
    const sourceLink = page.locator('[data-krill="open-question-opening-link"][data-krill-question-id="q-flag-store"]');
    await page.keyboard.press('Shift+Tab');
    assert(await sourceLink.evaluate(el => el === document.activeElement), 'Shift+Tab should reach the question source link');
    assert(await sourceLink.evaluate(el => el.matches(':focus-visible')), 'the source link needs a visible focus indicator');
    await page.keyboard.press('Enter');
    await page.waitForURL(`${url}#design-round-1`);
    assert(await page.locator('#design-round-1').evaluate(el => el === document.activeElement), 'following the source link must focus its round');
    const backLink = page.locator('[data-krill="revision-event-opened-back"][data-krill-question-id="q-flag-store"]');
    await keyboardFocus(page, '[data-krill="revision-event-opened-back"][data-krill-question-id="q-flag-store"]');
    await page.keyboard.press('Enter');
    await page.waitForURL(`${url}#open-question-q-flag-store`);
    assert(await page.locator('#open-question-q-flag-store').evaluate(el => el === document.activeElement), 'returning must focus the originating question row');
    assert.equal(await page.locator('#follow-up').inputValue(), draft, 'following links must keep the answer draft');
    assert(await page.locator(tick).isChecked(), 'following links must keep the question ticked');
    await page.keyboard.press('Shift+Tab');
    assert(await send.evaluate(el => el === document.activeElement), 'Shift+Tab from the question row should return to Send answer');
    assert(await send.evaluate(el => el.matches(':focus-visible')), 'the Send answer focus must be visible');
    if (js) await page.evaluate(() => { window.fixtureDocumentMarker = true; });
    const request = page.waitForRequest(req => req.method() === 'POST' && req.url() === `${url}/answers`);
    await page.keyboard.press('Enter');
    assert.equal(Boolean((await request).headers()['hx-request']), js);
    if (js) {
      await page.locator('#send-follow-up.htmx-request .htmx-indicator').waitFor({ state: 'visible' });
      assert(await send.isDisabled(), 'only the sending control should be disabled while pending');
      await page.keyboard.press('Enter');
    }
    if (mode === 'success') {
      if (!js) await page.waitForURL(url);
      await page.getByText('Follow-up submitted.', { exact: true }).waitFor();
      await page.locator(tick).waitFor({ state: 'detached' });
    } else if (mode === 'refused') {
      await page.getByText(/Krill did not accept the answer/).waitFor();
      assert.equal(await page.locator('#follow-up').inputValue(), draft);
      assert(await page.locator(tick).isChecked());
    } else {
      const feedback = mode === 'unknown' ? /did not confirm whether/ : /recorded, but this session could not be fully refreshed/;
      await page.getByText(feedback).waitFor();
      assert.equal(await send.count(), 0);
      await keyboardFocus(page, '#check-design-session');
      const read = page.waitForRequest(req => req.url() === `${url}?check=answer`);
      await page.keyboard.press('Enter');
      assert.equal((await read).method(), 'GET');
      if (js) await page.locator('#check-design-session.htmx-request .htmx-indicator').waitFor({ state: 'visible' });
      await page.getByText(/Session checked/).waitFor();
      await page.locator('#open-questions').getByText(draft, { exact: true }).waitFor({ state: 'attached' });
      assert.equal(await page.locator(tick).count(), 0);
    }
    assert.equal(await page.locator('#design-session-round').count(), 1);
    const withoutFragment = (href) => href.split('#')[0];
    if (js) {
      assert.equal(await page.evaluate(() => window.fixtureDocumentMarker), true, 'answer or check reloaded the document');
      assert.equal(withoutFragment(page.url()), url);
    } else {
      assert.equal(withoutFragment(page.url()), mode === 'success' ? url : mode === 'refused' ? `${url}/answers` : `${url}?check=answer`);
    }
  } finally {
    await browser.close();
  }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
