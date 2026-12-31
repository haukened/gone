/* global Buffer */
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { reset, load } = require('./harness');

const FILL = 'A'.repeat(43);
const utf8 = (b) => new TextDecoder().decode(b);
const b64u = (b) => Buffer.from(b).toString('base64url');
const code = (want) => (e) => e.code === want;

function modules() {
  reset();
  load('crypto', 'cryptoV3', 'cryptoV4', 'cryptoReply');
  return { v3: window.goneCryptoV3, v4: window.goneCryptoV4, replies: window.goneCryptoReply };
}

test('generateKeys makes a non-extractable P-384 key and a fresh link secret', async () => {
  const { v4 } = modules();
  const a = await v4.generateKeys();
  const b = await v4.generateKeys();
  assert.equal(a.publicKey.length, 97);
  assert.equal(a.publicKey[0], 4);
  assert.equal(a.privateKey.extractable, false);
  assert.equal(a.privateKey.algorithm.namedCurve, 'P-384');
  await assert.rejects(crypto.subtle.exportKey('jwk', a.privateKey));
  assert.equal(a.linkSecret.length, 32);
  assert.notDeepEqual(a.linkSecret, b.linkSecret);
});

test('encryptV4 round-trips with a fresh non-extractable ephemeral key', async (t) => {
  const { v4 } = modules();
  const keys = await v4.generateKeys();
  const made = [];
  const generate = crypto.subtle.generateKey.bind(crypto.subtle);
  t.mock.method(crypto.subtle, 'generateKey', async (...args) => {
    const pair = await generate(...args);
    made.push(pair);
    return pair;
  });
  const a = await v4.encryptV4('hello', keys);
  const b = await v4.encryptV4('hello', keys);
  assert.equal(made.length, 2);
  assert.equal(made[0].privateKey.extractable, false);
  assert.equal(a.nonce.length, 12);
  assert.equal(a.ciphertext.length, 97 + 5 + 16);
  assert.notDeepEqual(a.ciphertext.subarray(0, 97), b.ciphertext.subarray(0, 97));
  assert.equal(utf8(await v4.decryptV4(a.ciphertext, a.nonce, keys)), 'hello');
});

test('encryptV4 refuses a bad public key or link secret', async () => {
  const { v3, v4 } = modules();
  const keys = await v4.generateKeys();
  const offCurve = new Uint8Array(97);
  offCurve[0] = 4;
  const hybrid = keys.publicKey.slice();
  hybrid[0] = 6 | (hybrid[96] & 1);
  const p256 = (await v3.generateKeyPair()).publicKey;
  for (const publicKey of [offCurve, hybrid, p256, Array.from(keys.publicKey), null]) {
    await assert.rejects(v4.encryptV4('x', { publicKey, linkSecret: keys.linkSecret }), code('invalid_key'));
  }
  for (const linkSecret of [undefined, new Uint8Array(0), new Uint8Array(31), new Uint8Array(33), 'A'.repeat(32)]) {
    await assert.rejects(v4.encryptV4('x', { publicKey: keys.publicKey, linkSecret }), code('invalid_key'));
  }
});

test('decryptV4 reports one generic error', async () => {
  const { v4 } = modules();
  const keys = await v4.generateKeys();
  const other = await v4.generateKeys();
  const enc = await v4.encryptV4('x', keys);
  const hybrid = enc.ciphertext.slice();
  hybrid[0] = 6 | (hybrid[96] & 1);
  const cases = [
    [enc.ciphertext.subarray(0, 112), enc.nonce, keys],
    [null, enc.nonce, keys],
    [enc.ciphertext, enc.nonce.subarray(0, 11), keys],
    [enc.ciphertext, null, keys],
    [hybrid, enc.nonce, keys],
    [enc.ciphertext, enc.nonce, other],
    [enc.ciphertext, enc.nonce, Object.assign({}, keys, { linkSecret: other.linkSecret })],
    [enc.ciphertext, enc.nonce, Object.assign({}, keys, { linkSecret: undefined })]
  ];
  for (const [blob, nonce, k] of cases) await assert.rejects(v4.decryptV4(blob, nonce, k), code('decrypt'));
});

test('replies.parse reads both versions and nothing else', async () => {
  const { v3, v4, replies } = modules();
  const k3 = await v3.generateKeyPair();
  const k4 = await v4.generateKeys();
  assert.deepEqual(replies.parse(v3.replyFragment(k3.publicKey, FILL)), { version: 3, publicKey: k3.publicKey, fill: FILL });
  assert.deepEqual(replies.parse(v4.replyFragment(k4.publicKey, k4.linkSecret, FILL)),
    { version: 4, publicKey: k4.publicKey, linkSecret: k4.linkSecret, fill: FILL });
  const invalid = [null, undefined, '', 'v4', 'v3:', 'v4:', `v4:${b64u(k4.publicKey)}.${FILL}`,
    `v3:${b64u(k3.publicKey)}.${FILL}.${FILL}`, 'v4:' + 'A'.repeat(600)];
  for (const s of invalid) assert.throws(() => replies.parse(s), code('invalid_fragment'), String(s));
  for (const s of ['v1:x', 'v5:x', 'v256:x']) assert.throws(() => replies.parse(s), code('unsupported_version'), s);
});

test('replies.decrypt uses the version of the saved link, never the server’s', async () => {
  const { v3, v4, replies } = modules();
  const k3 = await v3.generateKeyPair();
  const k4 = await v4.generateKeys();
  const saved = (keys, fragment) => ({ replyLink: `https://gone.test/reply/x#${fragment}`, publicKey: keys.publicKey, privateKey: keys.privateKey });
  const requests = [
    ['3', '4', saved(k3, v3.replyFragment(k3.publicKey, FILL))],
    ['4', '3', saved(k4, v4.replyFragment(k4.publicKey, k4.linkSecret, FILL))]
  ];
  for (const [version, other, entry] of requests) {
    const frag = replies.parse(entry.replyLink.split('#')[1]);
    const enc = await replies.encrypt('reply', frag);
    assert.equal(utf8(await replies.decrypt(enc.ciphertext, enc.nonce, version, entry)), 'reply');
    for (const v of [other, '', null]) await assert.rejects(replies.decrypt(enc.ciphertext, enc.nonce, v, entry), /version/);
  }
  await assert.rejects(replies.decrypt(new Uint8Array(200), new Uint8Array(12), '4', {}), code('invalid_fragment'));
});

test('cryptoV4 and cryptoReply wait for their dependencies and load once', () => {
  reset();
  load('cryptoV4', 'cryptoReply');
  assert.equal(window.goneCryptoV4, undefined);
  assert.equal(window.goneCryptoReply, undefined);
  load('crypto', 'cryptoV3', 'cryptoV4', 'cryptoReply');
  const first = [window.goneCryptoV4, window.goneCryptoReply];
  load('cryptoV4', 'cryptoReply');
  assert.deepEqual([window.goneCryptoV4 === first[0], window.goneCryptoReply === first[1]], [true, true]);
});
