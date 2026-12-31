'use strict';

// The reply page, /reply/{id}#v4:<pubkey>.<link secret>.<fill>: the person
// who holds the secret answers a request. The fragment is validated before any request,
// then a read-only check confirms the request is still open, so nobody types
// a secret into a dead link. It then provides window.goneSubmitTarget, which
// the shared send-form scripts (loaded after this one) use to encrypt to the
// requester's public key and link secret (protocol v4, or v3 for an older
// link) and PUT the single reply.
(function replyFlow() {
  if (window.goneSubmitTarget) return;
  const util = window.goneUtil;
  const i18n = window.goneI18n;
  const replies = window.goneCryptoReply;
  const uploader = window.goneUpload;
  if (!util || !util.allPresent([i18n, replies, uploader, window.goneCrypto, document.getElementById('view-sent')])) return;

  const ID_RE = /^[0-9a-f]{32}$/;
  const VIEWS = ['check', 'compose', 'sent', 'gone'];
  const BAD_LINK = 'js.reply.badLink';
  const NEWER = 'js.reply.newer';
  const BAD_KEY = 'js.reply.badKey';
  const NETWORK_ERROR = 'js.common.networkRetry';
  const CHECK_ERRORS = new Map([
    [400, BAD_LINK],
    [429, 'js.common.tooMany'],
    [503, 'js.common.busy']
  ]);
  const TITLES = { compose: 'js.reply.titleCompose', sent: 'js.reply.titleSent', gone: 'js.detail.titleGone' };

  const byId = function (id) { return document.getElementById(id); };

  // viewId maps a view name to its element id; the compose view is #compose.
  function viewId(v) {
    return v === 'compose' ? 'compose' : `view-${v}`;
  }

  function switchTo(name) {
    util.showView(VIEWS, name, TITLES, viewId);
  }

  // showCheckError shows a link or network problem's message key.
  function showCheckError(key, retryable) {
    i18n.clear(byId('check-status'));
    i18n.set(byId('check-error-text'), key);
    byId('check-error').hidden = false;
    byId('check-retry').hidden = !retryable;
  }

  // readLink validates the id and fragment. Returns {id, frag} or {problem}.
  function readLink() {
    const parts = location.pathname.split('/');
    const id = parts[parts.length - 1];
    if (!ID_RE.test(id)) return { problem: BAD_LINK };
    try {
      return { id: id, frag: replies.parse(String(location.hash).replace(/^#/, '')) };
    } catch (e) {
      return { problem: e.code === 'unsupported_version' ? NEWER : BAD_LINK };
    }
  }

  function setExpiry(value) {
    const node = byId('reply-expires');
    const when = new Date(value);
    if (!node || Number.isNaN(when.getTime())) return;
    i18n.value(node, { date: when.toISOString(), style: 'datetime' });
    node.setAttribute('datetime', when.toISOString());
  }

  // checkOpen asks whether the request can still be answered.
  async function checkOpen(link) {
    i18n.set(byId('check-status'), 'js.common.checking');
    byId('check-error').hidden = true;
    let resp;
    try {
      resp = await fetch(new URL(`/api/request/${link.id}`, location.origin).href, {
        headers: { 'X-Gone-Fill': link.frag.fill }, mode: 'same-origin', credentials: 'same-origin', redirect: 'error', cache: 'no-store'
      });
    } catch {
      showCheckError(NETWORK_ERROR, true);
      return;
    }
    if (resp.status === 404) {
      switchTo('gone');
      return;
    }
    if (resp.status !== 200) {
      showCheckError(CHECK_ERRORS.get(resp.status) || 'js.common.server', resp.status !== 400);
      return;
    }
    const body = await resp.json().catch(function () { return {}; });
    setExpiry(body.expires_at);
    switchTo('compose');
  }

  // makeTarget encrypts the form's message and files to the requester's key
  // and sends them as the request's one reply. It is installed before the
  // link is known, because the send-form scripts take it when they load, and
  // fails (the form is hidden anyway) until ref.link holds a valid link.
  function makeTarget(ref) {
    return {
      encrypt: async function (message, files) {
        const link = ref.link;
        const plaintext = await uploader.buildPlaintext(message, files);
        try {
          return { encResult: await replies.encrypt(plaintext, link.frag) };
        } catch (e) {
          if (e.code === 'invalid_key') e.userMessage = BAD_KEY;
          throw e;
        } finally {
          plaintext.fill(0);
        }
      },
      upload: async function (enc, onProgress) {
        const link = ref.link;
        const headers = {
          'X-Gone-Version': String(link.frag.version),
          'X-Gone-Nonce': window.goneCrypto.b64urlEncode(enc.encResult.nonce),
          'X-Gone-Fill': link.frag.fill,
          'Content-Type': 'application/octet-stream'
        };
        onProgress(0, enc.encResult.ciphertext.length);
        const res = await uploader.send(enc.encResult.ciphertext, headers, onProgress, { method: 'PUT', path: `/api/request/${link.id}/reply` });
        if (res.status === 404) switchTo('gone');
        if (res.status !== 201) throw new Error(res.status === 404 ? 'js.request.gone' : uploader.uploadErrorMessage(res.status));
        return res.json || {};
      },
      show: function () { switchTo('sent'); },
      wipe: function (enc) { enc.encResult.ciphertext.fill(0); }
    };
  }

  // ref.link is set once a valid link has been set up.
  const ref = { link: null };

  // onHashChange sets the page up again when the full link is pasted into
  // this tab after a link problem (a same-document navigation, so no script
  // would otherwise run). It is listening only while the link is bad, so a
  // valid page is never set up twice: the retry handler is bound once.
  function onHashChange() {
    if (!location.hash) return;
    window.removeEventListener('hashchange', onHashChange);
    setUp();
  }

  function setUp() {
    const link = readLink();
    // The key, link secret and fill token now live only in memory; a reload shows the bad-link page.
    util.clearFragment();
    if (link.problem) {
      window.addEventListener('hashchange', onHashChange);
      showCheckError(link.problem, false);
      return;
    }
    ref.link = link;
    byId('check-retry').addEventListener('click', function () { checkOpen(link); });
    checkOpen(link);
  }

  function start() {
    window.goneSubmitTarget = makeTarget(ref);
    setUp();
  }

  start();
})();
