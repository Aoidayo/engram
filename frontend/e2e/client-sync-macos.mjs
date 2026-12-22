// Run against the isolated, engramclient-tagged Go test executable on macOS.
// See tools/client/README.md for the command. This does not use the normal e2e server.
import { chromium, expect } from '@playwright/test';
import { mkdtemp, mkdir, open, readFile, readdir, rm, stat } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { spawn, execFileSync } from 'node:child_process';
import http from 'node:http';
import assert from 'node:assert/strict';

const executable = process.argv[2];
assert.ok(process.platform === 'darwin' && executable, 'Provide the macOS client acceptance test executable');
const root = await mkdtemp(join(tmpdir(), 'engram-sync-acceptance-'));
const wait = ms => new Promise(resolve => setTimeout(resolve, ms));
const children = [];
const username = 'phase-test';
const password = 'test-password-CHANGE_ME';
let browser, proxy, local, remote, localPage, remotePage;
let partition = false;
let syncCalls = 0;
let autoCalls = 0;

async function start(name) {
  const dir = join(root, name);
  await mkdir(dir, { recursive: true });
  const ready = join(dir, 'acceptance-ready');
  await rm(ready, { force: true });
  const log = await open(join(root, `${name}.log`), 'a');
  const child = spawn(resolve(executable), ['-test.run=^TestClientAcceptanceProcess$', '-test.timeout=0'], {
    env: { ...process.env, ENGRAM_ACCEPTANCE_DIR: dir },
    stdio: ['ignore', log.fd, log.fd],
  });
  children.push(child);
  await log.close();
  for (let attempt = 0; attempt < 100; attempt++) {
    const port = Number(await readFile(ready, 'utf8').catch(() => ''));
    if (port) return { child, dir, url: `http://127.0.0.1:${port}` };
    assert.equal(child.exitCode, null, `${name} core exited`);
    await wait(100);
  }
  throw Error(`${name} core readiness timeout`);
}

async function stop(child, signal = 'SIGTERM') {
  if (child.exitCode !== null || child.signalCode !== null) return;
  const done = new Promise((resolve, reject) => {
    child.once('exit', resolve);
    child.once('error', reject);
  });
  child.kill(signal);
  await Promise.race([done, wait(4000)]);
  assert.ok(child.exitCode !== null || child.signalCode !== null, 'Client core did not stop');
}

async function api(page, method, route, body) {
  const result = await page.evaluate(async ({ method, route, body }) => {
    const session = await (await fetch('/api/v1/auth/session')).json();
    const response = await fetch(route, {
      method,
      headers: { 'content-type': 'application/json', 'x-csrf-token': session.csrf_token },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    const text = await response.text();
    return { status: response.status, body: text ? JSON.parse(text) : null };
  }, { method, route, body });
  assert.ok(result.status >= 200 && result.status < 300, `${method} ${route}: ${result.status}`);
  return result.body;
}

async function setup(page, url) {
  await page.goto(url);
  await api(page, 'POST', '/api/v1/auth/setup', { username, email: 'phase@example.com', password });
  await api(page, 'POST', '/api/v1/auth/login', { username, password });
  await page.goto(`${url}/decks`);
}

async function seed(name) {
  const deck = await api(remotePage, 'POST', '/api/v1/decks', { name });
  const type = await api(remotePage, 'POST', `/api/v1/decks/${deck.id}/note-types`, {
    name: 'Acceptance Basic',
    config: {
      kind: 'normal',
      fields: [{ id: 'f-front', name: 'Front' }, { id: 'f-back', name: 'Back' }],
      templates: [{ id: 't-one', name: 'Card 1', qfmt: '{{Front}}', afmt: '{{FrontSide}}<hr id=answer>{{Back}}' }],
      css: '',
    },
  });
  await api(remotePage, 'POST', `/api/v1/decks/${deck.id}/notes`, {
    notes: [{ note_type: type.id, fields: { Front: 'question', Back: 'answer' } }],
  });
  return deck;
}

async function note(page, deck) {
  return (await api(page, 'GET', `/api/v1/decks/${deck.id}/notes`)).notes[0];
}
async function decks(page) {
  return (await api(page, 'GET', '/api/v1/decks')).decks;
}
async function tags(page, deck) {
  return (await note(page, deck)).tags ?? [];
}
async function edit(page, url, deck, tag) {
  const existing = await note(page, deck);
  await page.goto(`${url}/decks/${deck.id}/notes/${existing.id}/edit`);
  await page.getByTestId('note-tags-editor').fill(tag);
  const response = page.waitForResponse(r => r.request().method() === 'PATCH' && r.url().includes('/api/v1/notes/'));
  await page.getByTestId('note-submit').click();
  assert.equal((await response).status(), 200);
  await expect(page.getByTestId('note-submit')).toBeEnabled();
  assert.ok((await tags(page, deck)).includes(tag));
}
async function goDecks() {
  await localPage.goto(`${local.url}/decks`);
  await expect(localPage.getByTestId('deck-list-sync')).toBeVisible();
}
function remoteReviews() {
  return Number(execFileSync('sqlite3', ['-readonly', join(remote.dir, 'engram.db'), 'SELECT count(*) FROM reviews;'], { encoding: 'utf8' }).trim());
}
async function setOffline(offline) {
  // Isolate just the remote transport. The local loopback server remains available.
  partition = offline;
  await localPage.evaluate(value => {
    localStorage.setItem('phase-test-offline', value ? '1' : '0');
    window.dispatchEvent(new Event(value ? 'offline' : 'online'));
  }, offline);
}

try {
  remote = await start('remote');
  local = await start('local');
  proxy = http.createServer((req, res) => {
    if (req.url.startsWith('/api/v1/decks')) syncCalls++;
    if (partition) {
      req.socket.destroy();
      return;
    }
    const forward = http.request(new URL(req.url, remote.url), {
      method: req.method,
      headers: { ...req.headers, host: new URL(remote.url).host },
    }, response => {
      res.writeHead(response.statusCode, response.headers);
      response.pipe(res);
    });
    forward.on('error', () => res.destroy());
    req.pipe(forward);
  });
  await new Promise(resolve => proxy.listen(0, '127.0.0.1', resolve));
  const proxyURL = `http://127.0.0.1:${proxy.address().port}`;
  browser = await chromium.launch({ headless: true });
  remotePage = await browser.newPage({ locale: 'en-US' });
  const context = await browser.newContext({ locale: 'en-US' });
  await context.addInitScript(() => {
    window.__ENGRAM_DESKTOP__ = true;
    Object.defineProperty(navigator, 'onLine', {
      configurable: true,
      get: () => localStorage.getItem('phase-test-offline') !== '1',
    });
  });
  localPage = await context.newPage();
  await localPage.clock.install();
  localPage.on('request', request => {
    if (request.url().endsWith('/api/v1/client/sync') && request.postDataJSON()?.action === 'auto') autoCalls++;
  });

  await setup(remotePage, remote.url);
  const selected = await seed('Selected Deck');
  const unselected = await seed('Unselected Deck');
  await setup(localPage, local.url);
  const syncButton = localPage.getByTestId('deck-list-sync');
  const dialog = localPage.getByRole('dialog');
  const profileFiles = async () => (await readdir(local.dir)).filter(name => name.startsWith('sync-profile-'));

  // A one-time API key must survive reopening the workspace without opting
  // into automatic synchronization or leaving any background request running.
  const apiKey = await api(remotePage, 'POST', '/api/v1/keys', {
    name: 'Preview saved connection', scopes: ['read', 'write', 'review'],
  });
  await syncButton.click();
  await dialog.getByLabel('Server address').fill(proxyURL);
  await dialog.getByText('Use an existing API key', { exact: true }).click();
  await dialog.getByLabel('Server API key').fill(apiKey.plaintext);
  await dialog.getByText('HTTP exposes', { exact: false }).click();
  await dialog.getByRole('button', { name: 'List server decks' }).click();
  await expect(dialog.getByText(selected.name, { exact: true })).toBeVisible();
  await localPage.keyboard.press('Escape');
  // Reopening Sync in the same session must also reuse the saved connection.
  await syncButton.click();
  await expect(dialog.getByText('Connection saved', { exact: false })).toBeVisible();
  await expect(dialog.getByLabel('Server API key')).toHaveCount(0);
  await localPage.keyboard.press('Escape');
  let savedProfiles = await profileFiles();
  assert.equal(savedProfiles.length, 1);
  const savedProfile = join(local.dir, savedProfiles[0]);
  assert.equal((await stat(savedProfile)).mode & 0o777, 0o600);
  assert.ok((await readFile(savedProfile, 'utf8')).includes(proxyURL));
  assert.equal((await stat(local.dir)).mode & 0o777, 0o700);
  assert.equal((JSON.parse(await readFile(savedProfile, 'utf8')).Selected ?? []).length, 0);
  const beforeReopen = autoCalls;
  await localPage.reload();
  await expect(syncButton).toBeVisible();
  await wait(1000);
  assert.equal(autoCalls, beforeReopen, 'saved connection ran without auto sync enabled');
  await syncButton.click();
  await expect(dialog.getByText('Connection saved', { exact: false })).toBeVisible();
  await expect(dialog.getByLabel('Server API key')).toHaveCount(0);
  await dialog.getByRole('button', { name: 'List server decks' }).click();
  await expect(dialog.getByText(selected.name, { exact: true })).toBeVisible();
  await dialog.getByRole('button', { name: 'Disable and forget credentials' }).click();
  await expect(dialog.getByText('Auto sync off', { exact: true })).toBeVisible();
  assert.deepEqual(await profileFiles(), []);
  await localPage.keyboard.press('Escape');
  await api(remotePage, 'DELETE', `/api/v1/keys/${apiKey.key.id}`);
  console.log('PASS API key persisted locally without enabling auto sync; reopening reused it without a key prompt');

  await syncButton.click();
  await dialog.getByLabel('Server address').fill(proxyURL);
  await dialog.getByLabel('Server username').fill(username);
  await dialog.getByLabel('Server password').fill(password);
  await dialog.getByText('HTTP exposes', { exact: false }).click();
  await dialog.getByRole('button', { name: 'Sign in and authorize' }).click();
  await expect(dialog.getByText(selected.name, { exact: true })).toBeVisible();
  for (const name of [selected.name, unselected.name]) {
    const row = dialog.getByText(name, { exact: true }).locator('../..');
    await row.getByRole('button', { name: 'Download', exact: true }).click();
    await expect(dialog.getByRole('checkbox', { name: `Select ${name}` })).toBeVisible();
  }
  await dialog.getByRole('checkbox', { name: `Select ${selected.name}` }).check();
  await dialog.getByRole('button', { name: 'Save and enable auto sync' }).click();
  await expect(dialog.getByText('Syncing 1 decks', { exact: false })).toBeVisible();
  const beforeFocus = autoCalls;
  await localPage.evaluate(() => window.dispatchEvent(new Event('focus')));
  await localPage.clock.fastForward(10_000);
  assert.equal(autoCalls, beforeFocus, 'focus advanced the automatic sync deadline');
  await localPage.clock.fastForward(30_000);
  await expect(dialog.getByText('Last successful auto sync', { exact: false })).toBeVisible();
  await localPage.keyboard.press('Escape');
  savedProfiles = await profileFiles();
  assert.equal(savedProfiles.length, 1);
  const selectedProfile = join(local.dir, savedProfiles[0]);
  assert.equal((await stat(selectedProfile)).mode & 0o777, 0o600);
  assert.ok((await readFile(selectedProfile, 'utf8')).includes(proxyURL));
  assert.equal((await stat(local.dir)).mode & 0o777, 0o700);
  const localDecks = await decks(localPage);
  const localSelected = localDecks.find(deck => deck.name === selected.name);
  const localUnselected = localDecks.find(deck => deck.name === unselected.name);
  assert.ok(localSelected && localUnselected);
  const summary = localPage.getByTestId(`deck-sync-status-${localSelected.id}`);
  const rowHistory = localPage.getByTestId(`deck-sync-details-${localSelected.id}`);
  await expect(summary).toContainText('Synced');
  await expect(rowHistory).toBeHidden();
  await localPage.getByTestId(`deck-manual-sync-${localSelected.id}`).click();
  await expect(summary).toContainText('Synced');
  await summary.hover();
  await expect(summary).toHaveCSS('cursor', 'pointer');
  await summary.click();
  await expect(summary).toHaveAttribute('aria-expanded', 'true');
  await expect(rowHistory.locator('time')).toHaveCount(2);
  await expect(rowHistory).toContainText('Matched at last sync');
  await summary.click();
  await expect(summary).toHaveAttribute('aria-expanded', 'false');
  await expect(rowHistory).toBeHidden();
  await summary.focus();
  await localPage.keyboard.press('Enter');
  await expect(rowHistory).toBeVisible();
  await localPage.keyboard.press('Escape');
  await expect(rowHistory).toBeHidden();
  console.log('PASS browser authorization, two downloads, selected scope, local profile permissions and auto sync');

  await setOffline(true);
  await edit(localPage, local.url, localSelected, 'offline-a');
  await edit(localPage, local.url, localUnselected, 'offline-b');
  await localPage.goto(`${local.url}/review?deck=${localSelected.id}`);
  await localPage.getByTestId('review-reveal').click();
  const review = localPage.waitForResponse(r => r.url().endsWith('/api/v1/review/answer') && r.request().method() === 'POST');
  await localPage.locator('[data-rating="3"]').click();
  assert.equal((await review).status(), 200);
  await goDecks();
  await expect(summary).toContainText('Pending sync');
  assert.equal(remoteReviews(), 0);
  assert.ok(!(await tags(remotePage, selected)).includes('offline-a'));
  await setOffline(false);
  await localPage.clock.fastForward(31_000);
  await expect.poll(() => tags(remotePage, selected), { timeout: 20000 }).toContain('offline-a');
  await expect.poll(remoteReviews, { timeout: 20000 }).toBe(1);
  await expect(summary).toContainText('Synced');
  assert.ok(!(await tags(remotePage, unselected)).includes('offline-b'));
  await localPage.evaluate(() => window.dispatchEvent(new Event('focus')));
  await wait(1200);
  assert.equal(remoteReviews(), 1);
  console.log('PASS network partition, local edit and review, reconnect, exactly-once review, unselected deck untouched');

  for (const [signal, tag] of [['SIGTERM', 'restart-normal'], ['SIGKILL', 'restart-killed']]) {
    await setOffline(true);
    await edit(localPage, local.url, localSelected, tag);
    await goDecks();
    await stop(local.child, signal);
    partition = false;
    local = await start('local');
    await goDecks();
    await setOffline(false);
    await localPage.clock.fastForward(31_000);
    await expect.poll(() => tags(remotePage, selected), { timeout: 20000 }).toContain(tag);
    console.log(`PASS ${signal} restart restored credentials and pending edit`);
  }

  // A full navigation within the workspace fires pagehide while an automatic check is waiting.
  // Navigating to about:blank in headless Chromium does not dispatch pagehide.
  await edit(localPage, local.url, localSelected, 'exit-flush');
  await localPage.evaluate(() => {
    history.pushState({}, '', '/decks');
    window.dispatchEvent(new PopStateEvent('popstate'));
  });
  await expect(syncButton).toBeVisible();
  assert.ok(!(await tags(remotePage, selected)).includes('exit-flush'));
  await localPage.evaluate(() => window.location.assign('/decks?after-exit'));
  await localPage.waitForURL('**/decks?after-exit');
  await expect.poll(() => tags(remotePage, selected), { timeout: 10000 }).toContain('exit-flush');
  await goDecks();
  console.log('PASS actual pagehide uploaded pending edit before reopening the workspace');

  await setOffline(true);
  await edit(localPage, local.url, localSelected, 'conflict-local');
  await edit(remotePage, remote.url, selected, 'conflict-remote');
  await goDecks();
  await setOffline(false);
  await localPage.clock.fastForward(31_000);
  await expect(syncButton).toContainText('1 conflicts or skipped items');
  assert.ok((await tags(localPage, localSelected)).includes('conflict-local'));
  assert.ok((await tags(remotePage, selected)).includes('conflict-remote'));
  console.log('PASS conflicting local and remote edits preserved and reported');

  const keys = await api(remotePage, 'GET', '/api/v1/keys');
  const issued = (Array.isArray(keys) ? keys : keys.keys).find(key => key.name === 'Engram Desktop');
  assert.ok(issued);
  await api(remotePage, 'DELETE', `/api/v1/keys/${issued.id}`);
  await localPage.clock.fastForward(61_000);
  await expect(syncButton).toContainText('Authorization expired or insufficient. Reconnect to continue.');
  const before = syncCalls;
  await localPage.evaluate(() => {
    window.dispatchEvent(new Event('focus'));
    window.dispatchEvent(new Event('online'));
  });
  await wait(1300);
  assert.equal(syncCalls, before);
  await syncButton.click();
  await dialog.getByRole('button', { name: 'Disable and forget credentials' }).click();
  await expect(dialog.getByText('Auto sync off', { exact: true })).toBeVisible();
  assert.equal((await decks(localPage)).length, 2);
  assert.deepEqual(await profileFiles(), []);
  console.log('PASS revoked key paused automatic sync; disable removed the local profile and retained both local decks');
} catch (error) {
  if (localPage) await localPage.screenshot({ path: join(root, 'failure.png') }).catch(() => {});
  console.error('Acceptance failed:', error.message);
  process.exitCode = 1;
} finally {
  // Remove only the temporary local profile even after a failed assertion.
  if (localPage && local) {
    try {
      if (local.child.exitCode !== null || local.child.signalCode !== null) local = await start('local');
      await localPage.goto(`${local.url}/decks`);
      await expect.poll(async () => {
        try {
          await api(localPage, 'POST', '/api/v1/client/sync', { action: 'forget' });
          return true;
        } catch { return false; }
      }, { timeout: 5000 }).toBe(true);
    } catch { console.error('Could not remove temporary profile; see local test logs.'); process.exitCode = 1; }
  }
  if (browser) await browser.close();
  if (proxy) {
    proxy.closeAllConnections();
    proxy.close();
  }
  for (const child of children) await stop(child).catch(error => { console.error(error.message); process.exitCode = 1; });
  console.log(`Isolated acceptance logs: ${root}`);
}
