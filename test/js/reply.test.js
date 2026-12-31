/* global Buffer, document */
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { reset, load, h, waitFor, captureConsole } = require('./harness');
const { fakeResponse, installFetch, FakeXHR } = require('./fakes');

const ID = 'a'.repeat(32);
// A fill token is strict base64url: the last character carries two zero bits.
const FILL = 'F'.repeat(42) + 'A';
const MODULES = ['util', 'crypto', 'cryptoV3', 'cryptoV4', 'cryptoReply', 'fileMeta', 'envelope', 'icons', 'submitFiles', 'submitMeter', 'submitUpload', 'reply', 'submit'];
const json = (status, body) => () => Object.assign(fakeResponse({ status }), { json: async () => body });
const b64u = (b) => Buffer.from(b).toString('base64url');

function replyPage(env) {
  const view = (id, hidden, kids, heading) => h('div', { id, hidden }, [h('h1', { id: heading }), ...kids]);
  const form = h('form', { id: 'create-secret', dataset: { maxBytes: '132', overhead: '97' }, elements: { namedItem: () => null } }, [
    h('textarea', { id: 'secret' }),
    h('div', { id: 'drop-zone' }, [h('input', { id: 'secret-files' })]),
    h('ul', { id: 'file-list', hidden: true }),
    h('div', { id: 'size-box' }), h('progress', { id: 'size-meter' }), h('span', { id: 'size-label' }),
    h('div', { id: 'size-warning', hidden: true }, [h('p', { id: 'size-warning-text' })]),
    h('button', { type: 'submit' }, [h('span', { textContent: 'Send securely' })]),
    h('progress', { id: 'upload-progress', hidden: true }),
    h('span', { id: 'submit-hint' }, [h('time', { id: 'reply-expires' })]),
    h('div', { id: 'submit-error', hidden: true }, [h('p', { id: 'submit-error-content' })])
  ]);
  env.document.body.append(
    view('view-check', false, [
      h('span', { id: 'check-status' }),
      h('div', { id: 'check-error', hidden: true }, [h('p', { id: 'check-error-text' })]),
      h('button', { id: 'check-retry', hidden: true })
    ], 'check-heading'),
    view('compose', true, [form], 'compose-heading'),
    view('view-sent', true, [], 'sent-heading'),
    view('view-gone', true, [], 'gone-heading')
  );
  return (id) => env.document.getElementById(id);
}

async function keys() {
  reset();
  load('crypto', 'cryptoV3', 'cryptoV4');
  return window.goneCryptoV4.generateKeys();
}

// fragment renders kp's v4 reply-link fragment, with its '#'.
const fragment = (kp) => `#v4:${b64u(kp.publicKey)}.${b64u(kp.linkSecret)}.${FILL}`;

async function boot(t, opts) {
  const o = opts || {};
  const kp = o.kp || await keys();
  const hash = o.hash !== undefined ? o.hash : fragment(o.pub ? Object.assign({}, kp, { publicKey: o.pub }) : kp);
  const env = reset(`https://gone.test/reply/${o.id || ID}${hash}`);
  const $ = replyPage(env);
  const logs = captureConsole(t);
  const calls = installFetch(o.fetch || [json(200, { state: 'open', expires_at: '2030-01-01T00:00:00Z' })]);
  FakeXHR.reset();
  globalThis.XMLHttpRequest = FakeXHR;
  load(...MODULES);
  return { env, $, calls, logs, kp };
}

const type = (b, text) => { b.$('secret').value = text; b.$('secret').dispatch('input'); };
const send = (b) => b.$('create-secret').dispatch('submit');

test('an open request shows the form, and the reply is sealed to the requester', async (t) => {
  const b = await boot(t);
  await waitFor(() => !b.$('compose').hidden);
  assert.equal(b.calls[0].url, `https://gone.test/api/request/${ID}`);
  assert.equal(b.calls[0].init.headers['X-Gone-Fill'], FILL);
  assert.equal(b.$('reply-expires').getAttribute('datetime'), '2030-01-01T00:00:00.000Z');
  type(b, 'hunter2');
  assert.match(b.$('size-label').textContent, /^120 B/);
  let sent;
  FakeXHR.onSend = (x) => { sent = x; x.respond(201, { expires_at: '2030-01-01T00:00:00Z' }); };
  send(b);
  await waitFor(() => !b.$('view-sent').hidden);
  assert.equal(sent.method, 'PUT');
  assert.equal(sent.url, `/api/request/${ID}/reply`);
  assert.equal(sent.headers['X-Gone-Version'], '4');
  assert.equal(sent.headers['X-Gone-Fill'], FILL);
  assert.equal(document.title, 'Gone · Sent');
  assert.equal(b.$('secret').value, '');
  assert.equal(sent.body.every((x) => x === 0), true, 'ciphertext wiped after send');
});

test('the sealed reply opens with the requester’s private key', async (t) => {
  const b = await boot(t);
  await waitFor(() => !b.$('compose').hidden);
  type(b, 'for your eyes');
  let copy;
  FakeXHR.onSend = (x) => { copy = { body: x.body.slice(), nonce: x.headers['X-Gone-Nonce'] }; x.respond(201, {}); };
  send(b);
  await waitFor(() => !b.$('view-sent').hidden);
  const nonce = new Uint8Array(Buffer.from(copy.nonce, 'base64url'));
  const pt = await window.goneCryptoV4.decryptV4(copy.body, nonce, b.kp);
  assert.equal(new TextDecoder().decode(pt), 'for your eyes');
});

test('a v3 link from before protocol v4 can still be answered', async (t) => {
  await keys();
  const kp = await window.goneCryptoV3.generateKeyPair();
  const b = await boot(t, { kp, hash: `#v3:${b64u(kp.publicKey)}.${FILL}` });
  await waitFor(() => !b.$('compose').hidden);
  type(b, 'older link');
  let copy;
  FakeXHR.onSend = (x) => { copy = { body: x.body.slice(), headers: x.headers }; x.respond(201, {}); };
  send(b);
  await waitFor(() => !b.$('view-sent').hidden);
  assert.equal(copy.headers['X-Gone-Version'], '3');
  const nonce = new Uint8Array(Buffer.from(copy.headers['X-Gone-Nonce'], 'base64url'));
  const pt = await window.goneCryptoV3.decryptV3(copy.body, nonce, kp.privateKey, kp.publicKey);
  assert.equal(new TextDecoder().decode(pt), 'older link');
});

test('the link secret and public key are never sent', async (t) => {
  const b = await boot(t);
  await waitFor(() => !b.$('compose').hidden);
  type(b, 'x');
  let sent;
  FakeXHR.onSend = (x) => { sent = JSON.stringify([x.url, x.headers, Buffer.from(x.body).toString('hex')]); x.respond(201, {}); };
  send(b);
  await waitFor(() => !b.$('view-sent').hidden);
  sent += JSON.stringify(b.calls);
  for (const part of [b.kp.linkSecret, b.kp.publicKey]) {
    assert.equal(sent.includes(b64u(part)) || sent.includes(Buffer.from(part).toString('hex')), false);
  }
});

test('a request answered meanwhile switches to the gone view', async (t) => {
  const b = await boot(t);
  await waitFor(() => !b.$('compose').hidden);
  type(b, 'x');
  FakeXHR.onSend = (x) => x.respond(404);
  send(b);
  await waitFor(() => !b.$('view-gone').hidden);
});

test('other upload failures stay on the form with a message', async (t) => {
  const b = await boot(t);
  await waitFor(() => !b.$('compose').hidden);
  type(b, 'x');
  FakeXHR.onSend = (x) => x.respond(413);
  send(b);
  await waitFor(() => !b.$('submit-error').hidden);
  assert.match(b.$('submit-error-content').textContent, /too large/i);
});

test('a public key that is not on the curve cannot be answered', async (t) => {
  const bad = new Uint8Array(97);
  bad[0] = 4;
  const b = await boot(t, { pub: bad });
  await waitFor(() => !b.$('compose').hidden);
  type(b, 'x');
  send(b);
  await waitFor(() => !b.$('submit-error').hidden);
  assert.match(b.$('submit-error-content').textContent, /link is damaged/);
  assert.equal(FakeXHR.instances.length, 0);
});

test('a closed request shows the gone view before anything is typed', async (t) => {
  const b = await boot(t, { fetch: [json(404, {})] });
  await waitFor(() => !b.$('view-gone').hidden);
  assert.equal(b.$('compose').hidden, true);
});

test('check errors offer a retry where it can help', async (t) => {
  const b = await boot(t, { fetch: [json(429, {}), () => { throw new Error('offline'); }, json(500, {}), json(200, {})] });
  await waitFor(() => !b.$('check-error').hidden);
  assert.match(b.$('check-error-text').textContent, /Too many requests/);
  assert.equal(b.$('check-retry').hidden, false);
  b.$('check-retry').click();
  await waitFor(() => /reach the server/.test(b.$('check-error-text').textContent));
  b.$('check-retry').click();
  await waitFor(() => /server had a problem/.test(b.$('check-error-text').textContent));
  b.$('check-retry').click();
  await waitFor(() => !b.$('compose').hidden);
  assert.equal(b.$('reply-expires').textContent, '');
});

test('a rejected link says so without retry', async (t) => {
  const b = await boot(t, { fetch: [json(400, {})] });
  await waitFor(() => !b.$('check-error').hidden);
  assert.equal(b.$('check-retry').hidden, true);
});

test('malformed links are rejected before any request', async (t) => {
  const kp = await keys();
  const cases = [
    { hash: '' },
    { hash: `#v4:${b64u(kp.publicKey)}` },
    { hash: `#v4:${b64u(kp.publicKey)}.${FILL}` },
    { id: 'nope' },
    { hash: `#v5:${b64u(kp.publicKey)}.${FILL}`, message: /newer version/ }
  ];
  for (const c of cases) {
    const b = await boot(t, Object.assign({ kp }, c));
    assert.equal(b.$('check-error').hidden, false, JSON.stringify(c));
    assert.match(b.$('check-error-text').textContent, c.message || /isn’t complete/);
    assert.equal(b.calls.length, 0);
  }
});

test('with no valid link the reply target refuses to encrypt or send', async (t) => {
  const b = await boot(t, { hash: '' });
  // Nothing is sealed or sent without a link; the compose view is hidden anyway.
  await assert.rejects(window.goneSubmitTarget.encrypt('x', []), TypeError);
  const enc = { encResult: { nonce: new Uint8Array(12), ciphertext: new Uint8Array(1) } };
  await assert.rejects(window.goneSubmitTarget.upload(enc, () => {}), TypeError);
  assert.equal(b.calls.length, 0);
});

test('the script does nothing on other pages or twice', (t) => {
  reset('https://gone.test/');
  captureConsole(t);
  load(...MODULES);
  assert.equal(window.goneSubmitTarget, undefined);
  window.goneSubmitTarget = { mine: true };
  load('reply');
  assert.deepEqual(window.goneSubmitTarget, { mine: true });
});

test('the key, link secret and fill token leave the address bar once read; a reload is a bad link', async (t) => {
  const kp = await keys();
  const b = await boot(t, { kp });
  assert.deepEqual(b.env.replaced, [`/reply/${ID}`]);
  assert.equal(globalThis.location.hash, '');
  await waitFor(() => !b.$('compose').hidden);
  assert.equal(b.calls[0].init.headers['X-Gone-Fill'], FILL);

  const again = await boot(t, { kp, hash: '' });
  assert.equal(again.calls.length, 0);
  assert.equal(again.$('check-error').hidden, false);
  assert.match(again.$('check-error-text').textContent, /isn’t complete/);
});

test('a link pasted into the tab sets up a page that showed a bad link, once', async (t) => {
  const kp = await keys();
  const b = await boot(t, { kp, hash: '', fetch: [json(200, { state: 'open', expires_at: '2030-01-01T00:00:00Z' }), json(404, {})] });
  assert.equal(b.$('check-error').hidden, false);
  const paste = (hash) => {
    globalThis.location.hash = hash;
    b.env.windowListeners.hashchange();
  };
  paste('');
  paste(`#v4:${b64u(kp.publicKey)}`);
  assert.equal(b.calls.length, 0);
  assert.equal(b.$('check-error').hidden, false);

  paste(fragment(kp));
  await waitFor(() => !b.$('compose').hidden);
  assert.equal(b.calls[0].init.headers['X-Gone-Fill'], FILL);
  assert.equal(globalThis.location.hash, '');
  assert.equal(b.$('check-error').hidden, true);

  // The send form now seals to the requester's key, as for any valid link.
  const enc = await window.goneSubmitTarget.encrypt('pasted reply', []);
  assert.equal(enc.encResult.nonce.length, 12);

  // Set up once: the page stops listening, so nothing can check again.
  assert.equal(b.env.windowListeners.hashchange, undefined);
  assert.equal(b.calls.length, 1);
});
