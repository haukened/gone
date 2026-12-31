/* global Buffer, __dirname */
'use strict';

// Shared protocol vectors (test/vectors, docs/protocol.md section 9). The Go
// reference implementation generates them; the browser code must agree.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { reset, load } = require('./harness');

const VECTOR_DIR = path.join(__dirname, '..', 'vectors');

const readVectors = (name) => JSON.parse(fs.readFileSync(path.join(VECTOR_DIR, name + '.json'), 'utf8'));
const hex = (s) => new Uint8Array(Buffer.from(s || '', 'hex'));
const toHex = (b) => Buffer.from(b).toString('hex');
const text = (s) => new TextDecoder().decode(hex(s));

// modules loads the browser modules the vectors exercise.
function modules() {
  reset();
  load('crypto', 'fileMeta', 'envelope');
  return { gc: window.goneCrypto, env: window.goneEnvelope, meta: window.goneFileMeta };
}

// envelopeCode maps an envelope.js error to its vector error code.
const envelopeCode = (e) => (e.message === 'too many files' ? 'too_many_files' : 'invalid_envelope');

test('AEAD vectors', async (t) => {
  const { gc } = modules();
  const v = readVectors('aead_v1');
  assert.equal(v.aad, 'gone:v1');
  for (const c of v.cases) {
    await t.test(c.name, async (st) => {
      if (c.error) {
        assert.equal(c.error, 'decrypt');
        await assert.rejects(gc.decrypt(hex(c.ciphertext), hex(c.nonce), hex(c.key)));
        return;
      }
      const pt = await gc.decrypt(hex(c.ciphertext), hex(c.nonce), hex(c.key));
      assert.equal(toHex(pt), c.plaintext || '');
      st.mock.method(globalThis.crypto, 'getRandomValues', (arr) => { arr.set(hex(c.nonce)); return arr; });
      const enc = await gc.encrypt(hex(c.plaintext), hex(c.key));
      assert.equal(toHex(enc.ciphertext), c.ciphertext);
    });
  }
});

// randomFeed mocks crypto.getRandomValues to return the given byte arrays
// in order: encryptV2 draws the salt first, then the nonce.
function randomFeed(st, ...chunks) {
  st.mock.method(globalThis.crypto, 'getRandomValues', (arr) => { arr.set(chunks.shift()); return arr; });
}

test('AEAD v2 vectors', async (t) => {
  const { gc } = modules();
  const v = readVectors('aead_v2');
  assert.equal(v.aad, 'gone:v2');
  assert.equal(v.hkdf_info, 'gone:v2 aead key');
  for (const c of v.cases) {
    await t.test(c.name, async (st) => {
      const pass = text(c.passphrase);
      if (c.error) {
        await assert.rejects(gc.decryptV2(hex(c.blob), hex(c.nonce), hex(c.key), pass), (e) => e.code === c.error);
        return;
      }
      const pt = await gc.decryptV2(hex(c.blob), hex(c.nonce), hex(c.key), pass);
      assert.equal(toHex(pt), c.plaintext || '');
      randomFeed(st, hex(c.salt), hex(c.nonce));
      const enc = await gc.encryptV2(hex(c.plaintext), hex(c.key), pass);
      assert.equal(toHex(enc.nonce), c.nonce);
      assert.equal(toHex(enc.ciphertext), c.blob);
    });
  }
});

test('GONE2 pack vectors', async (t) => {
  const { env } = modules();
  for (const c of readVectors('envelope_gone2').pack) {
    await t.test(c.name, () => {
      const files = (c.files || []).map((f) => ({ name: f.name, type: f.type, bytes: hex(f.data) }));
      if (c.error) {
        assert.throws(() => env.encode(c.message, files), (e) => envelopeCode(e) === c.error);
        return;
      }
      const out = env.encode(c.message, files);
      assert.equal(toHex(out), c.expected || '');
      const metas = files.map((f) => ({ name: f.name, type: f.type, size: f.bytes.length }));
      assert.equal(env.encryptedSize(c.message, metas), out.length + 16);
    });
  }
});

test('GONE2 unpack vectors', async (t) => {
  const { env } = modules();
  for (const c of readVectors('envelope_gone2').unpack) {
    await t.test(c.name, () => {
      if (c.error) {
        assert.throws(() => env.decode(hex(c.input)), (e) => envelopeCode(e) === c.error);
        return;
      }
      const out = env.decode(hex(c.input));
      assert.equal(out.message, text(c.message));
      const got = out.files.map((f) => ({ name: f.name, type: f.type, data: toHex(f.bytes) }));
      assert.deepEqual(got, c.files || []);
    });
  }
});

test('fragment vectors', () => {
  const { gc } = modules();
  for (const c of readVectors('fragment_v1').concat(readVectors('fragment_v2'))) {
    if (c.error) {
      assert.throws(() => gc.parseFragment(c.input), (e) => e.code === c.error, c.input);
      continue;
    }
    const f = gc.parseFragment(c.input);
    assert.equal(f.version, c.version, c.input);
    assert.equal(toHex(f.key), c.key, c.input);
  }
});

test('sanitize vectors', () => {
  const { meta } = modules();
  const v = readVectors('sanitize');
  v.names.forEach((c) => assert.equal(meta.sanitizeFileName(c.in), c.out, JSON.stringify(c.in)));
  v.types.forEach((c) => assert.equal(meta.safeType(c.in), c.out, JSON.stringify(c.in)));
});

test('server header vectors match the client checks', () => {
  const { gc } = modules();
  const v = readVectors('server_headers');
  v.versions.forEach((c) => assert.equal(gc.versions.map(String).includes(c.in), c.ok, JSON.stringify(c.in)));
  const nonceOK = (s) => {
    try {
      return gc.b64urlDecode(s).length === 12;
    } catch {
      return false;
    }
  };
  v.nonces.forEach((c) => assert.equal(nonceOK(c.in), c.ok, JSON.stringify(c.in)));
});

// p256Key imports a raw P-256 scalar and its public point as a WebCrypto
// ECDH private key (JWK), as the vectors fix both sides' keys.
function p256Key(d, pub) {
  const p = hex(pub);
  const b64u = (b) => Buffer.from(b).toString('base64url');
  const jwk = { kty: 'EC', crv: 'P-256', d: b64u(hex(d)), x: b64u(p.subarray(1, 33)), y: b64u(p.subarray(33)) };
  return crypto.subtle.importKey('jwk', jwk, { name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);
}

function v3Module() {
  reset();
  load('crypto', 'cryptoV3');
  return window.goneCryptoV3;
}

test('AEAD v3 vectors', async (t) => {
  const v3 = v3Module();
  const v = readVectors('aead_v3');
  assert.equal(v.aad, 'gone:v3');
  assert.equal(v.hkdf_info, 'gone:v3 aead key');
  for (const c of v.cases) {
    await t.test(c.name, async () => {
      const priv = await p256Key(c.priv_r, c.pub_r);
      if (c.error) {
        await assert.rejects(v3.decryptV3(hex(c.blob), hex(c.nonce), priv, hex(c.pub_r)), (e) => e.code === c.error);
        return;
      }
      const pt = await v3.decryptV3(hex(c.blob), hex(c.nonce), priv, hex(c.pub_r));
      assert.equal(toHex(pt), c.plaintext || '');
      const pubE = await crypto.subtle.importKey('raw', hex(c.pub_e), { name: 'ECDH', namedCurve: 'P-256' }, true, []);
      const eph = { privateKey: await p256Key(c.priv_e, c.pub_e), publicKey: pubE };
      const enc = await v3.sealWith(hex(c.plaintext), hex(c.pub_r), eph, hex(c.nonce));
      assert.equal(toHex(enc.ciphertext), c.blob);
    });
  }
});

test('AEAD v3 seal error vectors', async (t) => {
  const v3 = v3Module();
  const cases = readVectors('aead_v3').seal_errors;
  assert.ok(cases.length > 0);
  for (const c of cases) {
    await t.test(c.name, async () => {
      await assert.rejects(v3.encryptV3(hex(c.plaintext), hex(c.pub_r)), (e) => e.code === c.error);
    });
  }
});

// p384Key imports a raw P-384 scalar and its public point like p256Key.
function p384Key(d, pub) {
  const p = hex(pub);
  const b64u = (b) => Buffer.from(b).toString('base64url');
  const jwk = { kty: 'EC', crv: 'P-384', d: b64u(hex(d)), x: b64u(p.subarray(1, 49)), y: b64u(p.subarray(49)) };
  return crypto.subtle.importKey('jwk', jwk, { name: 'ECDH', namedCurve: 'P-384' }, false, ['deriveBits']);
}

function v4Module() {
  reset();
  load('crypto', 'cryptoV3', 'cryptoV4', 'cryptoReply');
  return window.goneCryptoV4;
}

test('AEAD v4 vectors', async (t) => {
  const v4 = v4Module();
  const v = readVectors('aead_v4');
  assert.equal(v.aad, 'gone:v4');
  assert.equal(v.hkdf_info, 'gone:v4 aead key');
  for (const c of v.cases) {
    await t.test(c.name, async () => {
      const to = { publicKey: hex(c.pub_r), linkSecret: hex(c.link_secret) };
      const keys = Object.assign({ privateKey: await p384Key(c.priv_r, c.pub_r) }, to);
      if (c.error) {
        await assert.rejects(v4.decryptV4(hex(c.blob), hex(c.nonce), keys), (e) => e.code === c.error);
        return;
      }
      assert.equal(toHex(await v4.decryptV4(hex(c.blob), hex(c.nonce), keys)), c.plaintext || '');
      const pubE = await crypto.subtle.importKey('raw', hex(c.pub_e), { name: 'ECDH', namedCurve: 'P-384' }, true, []);
      const eph = { privateKey: await p384Key(c.priv_e, c.pub_e), publicKey: pubE };
      assert.equal(toHex((await v4.sealWith(hex(c.plaintext), to, eph, hex(c.nonce))).ciphertext), c.blob);
    });
  }
});

test('AEAD v4 seal error vectors', async (t) => {
  const v4 = v4Module();
  const cases = readVectors('aead_v4').seal_errors;
  assert.ok(cases.length > 0);
  for (const c of cases) {
    await t.test(c.name, async () => {
      const to = { publicKey: hex(c.pub_r), linkSecret: hex(c.link_secret) };
      await assert.rejects(v4.encryptV4(hex(c.plaintext), to), (e) => e.code === c.error);
    });
  }
});

test('v4 reply fragment vectors', () => {
  const v4 = v4Module();
  for (const parse of [v4.parseReplyFragment, window.goneCryptoReply.parse]) {
    for (const c of readVectors('fragment_v4')) {
      if (c.error) {
        assert.throws(() => parse(c.input), (e) => e.code === c.error, c.input);
        continue;
      }
      const f = parse(c.input);
      assert.deepEqual([f.version, toHex(f.publicKey), toHex(f.linkSecret), f.fill], [4, c.key, c.link_secret, c.fill]);
      assert.equal(v4.replyFragment(f.publicKey, f.linkSecret, f.fill), c.input);
    }
  }
});

test('reply fragment vectors', () => {
  const v3 = v3Module();
  for (const c of readVectors('fragment_v3')) {
    if (c.error) {
      assert.throws(() => v3.parseReplyFragment(c.input), (e) => e.code === c.error, c.input);
      continue;
    }
    const f = v3.parseReplyFragment(c.input);
    assert.equal(toHex(f.publicKey), c.key);
    assert.equal(f.fill, c.fill);
    assert.equal(v3.replyFragment(f.publicKey, f.fill), c.input);
  }
});

test('secret links never accept the reply version', () => {
  const { gc } = modules();
  for (const name of ['fragment_v3', 'fragment_v4']) {
    const reply = readVectors(name).find((c) => !c.error);
    assert.throws(() => gc.parseFragment(reply.input), (e) => e.code === 'invalid_fragment' || e.code === 'unsupported_version');
  }
});
