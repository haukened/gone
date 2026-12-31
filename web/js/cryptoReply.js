'use strict';

// Picks the protocol version for a request's reply: v4 for every request
// made now, v3 for those made before it (docs/protocol.md section 4.4). The
// version always comes from the reply link, which the requester made, and
// never from the server. Exposed as window.goneCryptoReply.
(function cryptoReplyModule() {
  const v3 = window.goneCryptoV3;
  const v4 = window.goneCryptoV4;
  if (window.goneCryptoReply || !v3 || !v4) return;

  // parse parses a v3 or v4 reply-link fragment, without its '#', into
  // {version, publicKey, fill} plus linkSecret for v4. Throws code
  // "invalid_fragment" or "unsupported_version".
  function parse(fragment) {
    if (!String(fragment).startsWith('v3:')) return v4.parseReplyFragment(fragment);
    const f = v3.parseReplyFragment(fragment);
    return { version: v3.version, publicKey: f.publicKey, fill: f.fill };
  }

  // encrypt seals data for a parsed reply link.
  //
  // Returns {nonce, ciphertext}.
  function encrypt(data, frag) {
    return frag.version === v3.version ? v3.encryptV3(data, frag.publicKey) : v4.encryptV4(data, frag);
  }

  // savedFragment reads the fragment of the reply link saved with a request.
  function savedFragment(entry) {
    const link = String(entry.replyLink);
    return parse(link.slice(link.indexOf('#') + 1));
  }

  // decrypt opens the reply to a saved request, whose link holds the version
  // and link secret. version is what the server says the reply is; anything
  // but the link's own version is refused.
  async function decrypt(blob, nonce, version, entry) {
    const frag = savedFragment(entry);
    if (version !== String(frag.version)) throw new Error('version');
    if (frag.version === v3.version) return v3.decryptV3(blob, nonce, entry.privateKey, entry.publicKey);
    return v4.decryptV4(blob, nonce, { privateKey: entry.privateKey, publicKey: entry.publicKey, linkSecret: frag.linkSecret });
  }

  window.goneCryptoReply = Object.freeze({ parse: parse, encrypt: encrypt, decrypt: decrypt });
})();
