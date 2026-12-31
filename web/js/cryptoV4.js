'use strict';

// Protocol v4 (docs/protocol.md section 4.4): replies encrypted to a
// requester's ECDH P-384 public key and a random link secret, which travels
// only in the reply link and is never sent to the server. New requests
// always use v4; cryptoV3.js stays for requests made before it. Exposed as
// window.goneCryptoV4.
(function cryptoV4Module() {
  if (window.goneCryptoV4 || !window.goneCryptoCore || !window.goneCryptoEncoding || !window.goneCryptoV2Key) return;
  const core = window.goneCryptoCore;
  const enc = window.goneCryptoEncoding;
  const concat = window.goneCryptoV2Key.concat;
  const VERSION = 4;
  const PUBLIC_KEY_BYTES = 97;
  const LINK_SECRET_BYTES = 32;
  const TAG_BYTES = 16;
  const AAD_V4 = 'gone:v4';
  const HKDF_INFO_V4 = 'gone:v4 aead key';
  const MAX_FRAGMENT_CHARS = 512;
  const CURVE = { name: 'ECDH', namedCurve: 'P-384' };
  // Anchored, bounded character classes: linear time.
  const VERSION_RE = /^v([1-9][0-9]{0,2}):/;
  const PAYLOAD_RE = /^([A-Za-z0-9_-]{130})\.([A-Za-z0-9_-]{43})\.([A-Za-z0-9_-]{43})$/;

  const utf8 = (s) => new TextEncoder().encode(s);

  // generateKeys makes a request's secrets: a key pair whose private key is
  // non-extractable (it can be stored in IndexedDB and used to decrypt, but
  // script can never read its bytes) and the random link secret.
  //
  // Returns {privateKey, publicKey, linkSecret}; publicKey is the 97-byte raw
  // point.
  async function generateKeys() {
    const kp = await crypto.subtle.generateKey(CURVE, false, ['deriveBits']);
    const pub = new Uint8Array(await crypto.subtle.exportKey('raw', kp.publicKey));
    return { privateKey: kp.privateKey, publicKey: pub, linkSecret: core.randomBytes(LINK_SECRET_BYTES) };
  }

  function hasLength(b, n) {
    return b instanceof Uint8Array && b.length === n;
  }

  // isUncompressed reports whether b is a 97-byte uncompressed point
  // (0x04 || X || Y), the only encoding section 4.4 allows. WebCrypto
  // implementations may also import compressed and hybrid encodings.
  function isUncompressed(b) {
    return hasLength(b, PUBLIC_KEY_BYTES) && b[0] === 0x04;
  }

  async function importPublic(raw) {
    if (!isUncompressed(raw)) throw core.codedError('invalid_key');
    return crypto.subtle.importKey('raw', raw, CURVE, true, []);
  }

  // aeadKey runs ECDH and HKDF-SHA-384 into a non-extractable AES-GCM key:
  // HKDF(Z || linkSecret, salt = empty, info = "gone:v4 aead key" || pubE || pubR).
  // ends is {pubE, pubR, linkSecret}.
  async function aeadKey(privateKey, peer, ends, usage) {
    const z = new Uint8Array(await crypto.subtle.deriveBits({ name: 'ECDH', public: peer }, privateKey, 384));
    const ikm = concat(z, ends.linkSecret);
    z.fill(0);
    const hkdf = await crypto.subtle.importKey('raw', ikm, 'HKDF', false, ['deriveKey']);
    ikm.fill(0);
    const info = concat(concat(utf8(HKDF_INFO_V4), ends.pubE), ends.pubR);
    const params = { name: 'HKDF', hash: 'SHA-384', salt: new Uint8Array(0), info: info };
    return crypto.subtle.deriveKey(params, hkdf, { name: 'AES-GCM', length: 256 }, false, [usage]);
  }

  function aad(header) {
    return concat(utf8(AAD_V4), header);
  }

  // sealWith encrypts data for to = {publicKey, linkSecret} with the given
  // ephemeral key pair and nonce. encryptV4 supplies fresh ones; the vectors
  // supply fixed ones.
  async function sealWith(data, to, eph, nonce) {
    if (!hasLength(to.linkSecret, LINK_SECRET_BYTES)) throw core.codedError('invalid_key');
    const pt = core.toBytes(data);
    const peer = await importPublic(to.publicKey).catch(() => { throw core.codedError('invalid_key'); });
    const pubE = new Uint8Array(await crypto.subtle.exportKey('raw', eph.publicKey));
    const key = await aeadKey(eph.privateKey, peer, { pubE: pubE, pubR: to.publicKey, linkSecret: to.linkSecret }, 'encrypt');
    const ct = await crypto.subtle.encrypt(core.gcmParams(nonce, aad(pubE)), key, pt);
    return { nonce: nonce, ciphertext: concat(pubE, new Uint8Array(ct)) };
  }

  // encryptV4 seals data for to = {publicKey, linkSecret}, as parsed from the
  // reply link, with a fresh non-extractable ephemeral key and nonce. Rejects
  // with code "invalid_key" when the public key is not an uncompressed point
  // on the curve or the link secret has the wrong length.
  //
  // Returns {nonce, ciphertext} where ciphertext = pubE || ct || tag.
  async function encryptV4(data, to) {
    const eph = await crypto.subtle.generateKey(CURVE, false, ['deriveBits']);
    return sealWith(data, to, eph, core.randomBytes(core.NONCE_BYTES));
  }

  // decryptV4 opens a reply. keys is {privateKey, publicKey, linkSecret}, all
  // kept by the requester. Every failure rejects with the single code
  // "decrypt".
  async function decryptV4(blob, nonce, keys) {
    if (!blob || blob.length < PUBLIC_KEY_BYTES + TAG_BYTES || !hasLength(nonce, core.NONCE_BYTES) ||
      !hasLength(keys.linkSecret, LINK_SECRET_BYTES)) {
      throw core.codedError('decrypt');
    }
    const pubE = blob.subarray(0, PUBLIC_KEY_BYTES);
    try {
      const peer = await importPublic(pubE);
      const key = await aeadKey(keys.privateKey, peer, { pubE: pubE, pubR: keys.publicKey, linkSecret: keys.linkSecret }, 'decrypt');
      return new Uint8Array(await crypto.subtle.decrypt(core.gcmParams(nonce, aad(pubE)), key, blob.subarray(PUBLIC_KEY_BYTES)));
    } catch {
      throw core.codedError('decrypt');
    }
  }

  // payloadParts checks the version, then the shape, of a fragment.
  function payloadParts(s) {
    const v = typeof s === 'string' && s.length <= MAX_FRAGMENT_CHARS ? VERSION_RE.exec(s) : null;
    if (!v) throw core.codedError('invalid_fragment');
    if (Number(v[1]) !== VERSION) throw core.codedError('unsupported_version');
    const m = PAYLOAD_RE.exec(s.slice(v[0].length));
    if (!m) throw core.codedError('invalid_fragment');
    return m;
  }

  // decodePart decodes strict base64url (section 2.1).
  function decodePart(b64) {
    try {
      return enc.b64urlDecode(b64);
    } catch {
      throw core.codedError('invalid_fragment');
    }
  }

  // parseReplyFragment parses "v4:<pubkey>.<link secret>.<fill>" (section
  // 7.4) into {version, publicKey, linkSecret, fill}. Whether the key is on
  // the curve is checked when sealing.
  function parseReplyFragment(s) {
    const m = payloadParts(s);
    const publicKey = decodePart(m[1]);
    if (!isUncompressed(publicKey)) throw core.codedError('invalid_fragment');
    const linkSecret = decodePart(m[2]);
    decodePart(m[3]);
    return { version: VERSION, publicKey: publicKey, linkSecret: linkSecret, fill: m[3] };
  }

  // replyFragment renders the fragment for a request's public key, link
  // secret and fill token.
  function replyFragment(publicKey, linkSecret, fill) {
    return `v${VERSION}:${enc.b64urlEncode(publicKey)}.${enc.b64urlEncode(linkSecret)}.${fill}`;
  }

  window.goneCryptoV4 = Object.freeze({
    version: VERSION,
    generateKeys: generateKeys,
    encryptV4: encryptV4,
    decryptV4: decryptV4,
    sealWith: sealWith,
    parseReplyFragment: parseReplyFragment,
    replyFragment: replyFragment
  });
})();
