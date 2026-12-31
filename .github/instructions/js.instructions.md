---
applyTo: '**/*.js'
---
# JavaScript Authoring Guidelines for Gone

Purpose: Keep frontend code small, secure, maintainable, dependency‑light, and friendly to static analysis.
Target Runtime: Evergreen modern browsers (Chromium, Firefox, Safari) – ES2020+ features allowed when natively supported without polyfills.
ECMAScript Baseline: ES2022 (`eslint.config.cjs` `ecmaVersion`). Later features may be used only when the ESLint ruleset and all target browsers support them without polyfills. Always `use strict` in non-module files. Forbid `eval`, `new Function`, and dynamic imports from untrusted sources.
Files: `web/js/` holds small single-responsibility scripts (no bundler). Each is an IIFE that exposes at most one `window.gone*` namespace; load order is set by the `<script>` tags in `web/*.tmpl.html`: a module's dependencies load before it. The i18n parts (`i18nPattern.js` … `i18nLocale.js` → `i18n.js`) load in `<head>` from `partials.tmpl.html`; each page then loads the crypto parts (`cryptoEncoding.js` → `cryptoCore.js` → `cryptoCipher.js` → `cryptoV2*.js` → `crypto.js`, plus `cryptoV4.js` on request and reply pages, with `cryptoV3.js` and `cryptoReply.js` where replies are sent or opened) → `util.js` → `fileMeta.js` → `envelopeHeader.js` → `envelope.js` → flow modules → the page entry point (`submit.js`, `consume.js`, `manage.js`, `request.js`, `requestDetail.js`). When a file outgrows the complexity budget, split it into parts that load first and keep the original namespace as a facade that re-exports them (e.g. `consumeApi.js` over `consumeApi*.js`), so consumers do not change; shared helpers such as `goneUtil.showView` replace copied code.
Tests: zero-dependency `node:test` suites live in `test/js/` (run `task test-js`). Every new or changed module needs tests; keep coverage at 100% lines. The unit tests load scripts through `test/js/harness.js`, not the templates, so a new or reordered `<script>` tag is covered by the browser end-to-end tests in `test/e2e/` (Playwright; run `task e2e`), which load every page under the real CSP.

## Core Principles
1. Security First: Never send plaintext secrets or keys to the server; key only lives in the URL fragment. Avoid logging sensitive data. Keep crypto primitives minimal and on WebCrypto only: AES‑256‑GCM, PBKDF2‑SHA‑256 and HKDF‑SHA‑256 (v2 passphrases), ECDH P‑384 with HKDF‑SHA‑384 (v4 requests; P‑256 only for v3 requests made earlier).
2. Minimalism: No bundler or build-time module system. Split into a new file only when it materially reduces complexity or groups a single responsibility.
3. Stability: Avoid experimental APIs unless widely shipped. No external JS dependencies unless a critical security or standards need.
4. Deterministic Refactors: Any complexity or size reduction should preserve observable behavior and timing logging semantics.
5. Accessibility: Maintain focus management and semantic elements (e.g., `h2`, `button`, ARIA labels). Do not remove accessible names for brevity.

## Avoid XSS Risks
- Never manipulate the DOM with untrusted input via `innerHTML` or similar. Prefer `textContent` or explicit element creation.
- Do not use `innerHTML`, `outerHTML` or `insertAdjacentHTML`, even for static markup. Build icons with `window.goneIcons.make()` (DOM-built SVG). Rich text (a message with links or emphasis) goes through `goneI18n.set` with `{#slot}…{/slot}` slots that reuse the template's elements; plain text through `goneUtil.setText` or `textContent`. `goneUtil` exports `logTiming`, `sleep`, `allPresent`, `cryptoAvailable`, `setText`, `el`, `flashCopied`, `copyText`, `showView`, `isToken` (the strict 43-character bearer-token check) and `clearFragment` (replaces the URL with its path and query, no fragment, once a page has read a link key or token).

## Language & Syntax
- Use `const` by default; use `let` only when reassignment is required. NEVER use `var`.
- Avoid global symbol leakage: wrap logical areas in IIFEs or module scopes when we migrate to ES modules.
- Prefer early returns over deep nesting.
- Destructure only when it increases clarity (e.g., options objects). Avoid over‑destructuring mid‑expression chains.
- Template literals for string assembly (especially URLs) unless trivial concatenation with `+` improves clarity.
- Use strict equality `===` / `!==`; no loose equality.
- Optional chaining only if it meaningfully reduces guard noise without hiding failures (currently minimized until remote tooling updated).
- Do not extend built‑ins or monkey‑patch globals.

## Functions & Complexity
- Soft caps: Function length < 60 lines, cyclomatic complexity < 8. Exceeding requires refactor or documented exception.
- Decompose by responsibility: preparation, crypto, network, UI update, cleanup.
- Keep small pure helpers stateless. UI helpers may close over minimal DOM refs.
- Name async functions with verbs reflecting intent (`encryptSecret`, `uploadCiphertext`, `performUpload`).

## Performance & Memory
- Zero sensitive plaintext as soon as no longer needed (`secureWipe`).
- Avoid retaining secret data in closures, attributes, or logs.
- Avoid unnecessary array copies; operate on `Uint8Array` directly.
- Prefer explicit loops over regex for performance‑sensitive or security‑sensitive transforms (base64 padding trim).

## Cryptography Handling
- AES‑GCM with 12‑byte nonce and 32‑byte key in every version (`docs/protocol.md` §4):
  - v1: a random key; AAD `gone:v1`.
  - v2 (passphrase): the key comes from HKDF‑SHA‑256 over the link key and PBKDF2‑SHA‑256 of the passphrase; AAD is `gone:v2` plus the 21‑byte KDF header (`cryptoV2*.js`, §4.2).
  - v3 (request replies): ECDH P‑256 between the requester's key and a fresh ephemeral key, then HKDF‑SHA‑256; AAD is `gone:v3` plus the ephemeral public key (`cryptoV3.js`, §4.3). Only for requests made before v4.
  - v4 (request replies): ECDH P‑384, then HKDF‑SHA‑384 over the shared secret and the link secret; AAD is `gone:v4` plus the ephemeral public key (`cryptoV4.js`, §4.4). `cryptoReply.js` picks v3 or v4 from the reply link, never from the server.
- Fresh nonce per encryption. Never reuse.
- Link fragments, never transmitted to the server (all unpadded base64url):
  - share link: `/secret/{id}#v1:<key>` or `#v2:<key>`;
  - reply link: `/reply/{id}#v4:<public key>.<link secret>.<fill token>`;
  - manage link: `/manage/{id}#<manage token>` (no version).
- Enforce key length on import; throw early on mismatch.
- Verify version header before decrypt.

## DOM & UI
- Query elements once per flow; cache references.
- Use `textContent` or DOM nodes; never parse HTML strings.
- Never hardcode user-visible text. Use `goneI18n.set(node, 'js.key', args)` (and `setAttr`, `value`, `setTitle`) so the text follows a language change; use `goneI18n.plain` for text a person typed. Errors shown to people carry a message key. Never pass secret content as a message argument.
- Avoid constructing large interpolated HTML strings with dynamic user input.
- Manage focus after dynamic panel insertion.
- Keep imperative DOM creation for auditability (explicit `createElement` sequence).

## Error Handling & Logging
- Log with concise, greppable tags: `[gone]`, `[gone][timing]`.
- Always update user‑visible status on recoverable failure.
- Never log plaintext secret or key material.

## Network Calls
- Explicit headers: `X-Gone-Version`, `X-Gone-Nonce`, `X-Gone-TTL` on create; `X-Gone-Claim` on claim retry and acknowledge; `X-Gone-Manage` on status and revoke. Requests (`/api/request`, `/api/request/{id}` and its `/reply`, `/status` and `/revoke`) also use `X-Gone-Fill` to check and send a reply, and `X-Gone-Manage` for the requester's status, claim and cancel. Tokens only ever go in headers, never in URLs or bodies.
- Treat non‑2xx as failure; re‑enable UI with a slight delay for UX clarity.
- Ciphertext body is raw bytes; no JSON wrapping.

## Accessibility & UX
- Preserve accessible names and ARIA where required.
- Provide clear copy feedback and restore previous label after timeout.
- Use semantic elements (`button`, `time`, `p`, `h2`).

## Tooling & Static Analysis
- Rely on repo ESLint config; avoid inline disables. If required, add `// EXCEPTION:` with justification.
- Maintain timing log labels stable for simple performance regression tracking.

## Code Style Conventions
- Single quotes for JS literals; double quotes only inside embedded SVG/HTML attributes.
- camelCase for functions/variables; UPPER_CASE only for stable constants (currently minimal).
- Group related helpers and separate submit vs consume flows with comment banners.

## Refactor Playbook
1. Identify metric breach (length/complexity).
2. Extract helper(s) with clear name.
3. Insert calls; remove duplicated logic.
4. Re-run analysis; manual smoke (create, copy, consume).
5. Document exception if still above threshold.

## Migration Path (Optional Future)
- Phase 1: Split by responsibility into IIFE scripts (done; see `web/js/`). Move to ES modules if the script graph grows further.
- Phase 2: Add JSDoc typedefs for encrypted payload structure.
- TypeScript, a bundler and front-end frameworks are not planned: they need a build-time JS toolchain, which is a non-goal. See [Technical decisions](../../docs/decisions.md#web-client).

## Anti‑Patterns to Avoid
- Reintroducing `var`.
- Global mutable state for timing or counters (prefer local logs).
- Storing secrets in `localStorage`, `sessionStorage`, or query params. The one deliberate exception is IndexedDB for secret requests (`requestStore*.js`): the requester's private key (a non-extractable WebCrypto key) and manage token are kept there so the request survives closing the browser.
- Silent catch blocks without user feedback.
- Large HTML template strings with dynamic insertions.

## Pre-Commit JS Checklist
- [ ] No plaintext/key lingering after submit
- [ ] No `var` usages
- [ ] Function sizes & complexity within limits or justified
- [ ] Crypto invariants preserved (nonce fresh, key length 32, AAD unchanged)
- [ ] Accessibility unaffected (focus + labels)
- [ ] Timing logs intact
- [ ] ESLint & Codacy clean

