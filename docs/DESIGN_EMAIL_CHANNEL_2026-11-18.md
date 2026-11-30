# Email channel: wide-screen messages, Exchange and SMTP transports (design, 2026-11-18)

Owner request (2026-11-18): "Implement email notification channel as well. Make a separate design for notifications as emails, because emails are usually shown on a bigger screen. It should support Exchange servers and SMTP/IMAP servers." The owner leaves implementation to us and asked what they might be missing.

Status: design only. No code, no deploy, no lab access. Everything under "Existing code" was read in the repository on 2026-11-18; line numbers are from that reading. Statements about Microsoft and Google behaviour are outside knowledge and carry a confidence tag (see 4.7); nothing in this document was verified against a real tenant.

Rules that hold for every work package (from the owner and from `docs/DESIGN_NOTIFICATIONS.md`): an SRT/RIST stream ID is never shown (no `AlarmFacts` field for it, reflection guard `render_model_test.go:321-330`); `Title`, `Text()`, `Where()`, `MaxListed` and the webhook v1 contract do not change; nothing that works breaks (every existing email channel keeps working with no migration); every change is tested; secrets are stored encrypted like the existing channel secrets and never logged or returned; all egress goes through the `Guard`; times are UTC plus a relative age.

---

## 1. What the owner may be missing (decisions and facts we need)

Marked **OD-n** where the owner decides, **F-n** where the owner supplies a fact or does a task only they can do. Agents never type, store or see credentials (section 10.2).

| # | What | Why it matters |
|---|---|---|
| OD-1 | **Which Exchange?** Exchange Online (Microsoft 365), Exchange on-premises (2016/2019/SE), or both. | Decides the first transport: Microsoft Graph for Online, a plain SMTP Receive connector for on-prem. Recommendation if unknown: build the common work first (wide layout, SMTP hardening); Graph follows. |
| F-1 | **Exchange Online only: who registers the Entra app and who can grant admin consent?** Mail.Send is an application permission and needs a tenant admin to consent (a Global Administrator or Privileged Role Administrator; lower roles are not enough for Microsoft Graph application permissions, confidence medium). | Without that person nothing can be tested. The runbook (section 9.1) is written for them. |
| OD-2 | **Which mailbox sends?** Recommended: a dedicated shared mailbox (for example `service-health@yourdomain`) that the app may send as and nothing else. | Mail.Send as an application permission lets the app send as ANY mailbox in the tenant unless an Exchange policy restricts it. Restricting it to one mailbox is the most important security step (9.1, step 5). |
| F-2 | **Can the monitor host reach `login.microsoftonline.com:443` and `graph.microsoft.com:443` directly?** The notifier has **no HTTP proxy support** (`guard.go:176`, `Proxy: nil`, deliberately: a proxy would connect on the Guard's behalf). If `VDCM_MON_NOTIFY_ALLOW_HOSTS` is set these two names must be added to it. `docs/OPEN_QUESTIONS.md` A-20 already lists "or through a proxy" as an assumption. | If the monitor sits behind a mandatory proxy, Graph does not work and the fallback is an internal SMTP relay (or proxy support, which is out of scope here). |
| OD-3 | **Which Microsoft cloud?** Commercial (also GCC), US Gov (GCC High / DoD), or China (21Vianet). | Different login and Graph host names. We support a fixed list (`cloud` field), not free-form URLs (8.5). Default commercial. |
| F-3 | **Are all recipients inside your organisation, or are some external?** | Internal-only keeps everything simple (Direct Send or relay connector, no outbound reputation question). External recipients make SPF, DKIM, DMARC and Microsoft sending limits matter (9.5). |
| F-4 | **SPF, DKIM and DMARC of the sending domain are your mail administrator's job, not the monitor's.** The monitor does not sign mail. For Graph the mail leaves Exchange Online and is signed like any other mailbox mail if DKIM is enabled for the domain; for an on-prem relay, SPF must list the relay's address. | Mail that fails these goes to Junk or is dropped, and the monitor sees "250 accepted". |
| F-5 | **`VDCM_MON_PUBLIC_BASE_URL` must be set** (it is today only if someone set it; `docs/OPERATIONS.md:301`). Without it a message has no button and no link. | The "open the alarm" link is the most useful part of the mail. The test mail will warn when it is missing (6.9). |
| F-6 | **Does the monitor's UI certificate verify on the reader's PC?** The monitor generates a self-signed certificate by default (`VDCM_MON_TLS`, OPERATIONS 12.1). A mail link opens in the reader's browser, which will warn unless their PC trusts that CA. | Readers may stop clicking the link. Fix on your side: install the CA on the PCs or use a certificate from your own CA. |
| OD-4 | **Wide layout as the default for new channels, and when to switch existing channels.** Recommended: new channels default to `wide`; existing channels stay `compact` until an operator changes them (one click), and we flip them after you have seen the real mail in Outlook. | Rollout safety: nothing changes under your feet. |
| OD-5 | **Threading: do you want an alarm and its resolution in one conversation?** It needs the same subject on both mails, which gives up the "RESOLVED" word at the start of the subject. Recommended: off by default (`subjectStyle: "status"`, today's subjects), opt-in per channel (`"thread"`). | 6.6 explains why this cannot be both. |
| OD-6 | **Time zone.** UTC only today. Recommended: ship UTC in the first releases, add an optional per-channel `timeZone` in the second (shows "11:53 CET · 10:53 UTC"). | A NOC reading mail on a big screen probably wants local time. |
| OD-7 | **IMAP: what did you mean?** Our reading: you listed "SMTP/IMAP" the way a mail client's account dialog does, and only sending is needed. Recommended: build no IMAP in the first three releases. The one IMAP feature worth considering later is bounce / end-to-end canary detection (section 5). Please confirm that nothing else was meant. | IMAP is a receiving protocol; sending does not need it. Reading a mailbox adds a credential, an attack surface and a poller. |
| OD-8 | **Digest.** Recommended: no new digest engine. A rule's existing `groupWaitSeconds` (0 to 3600) already collects alarms of one rule into one mail per channel. What it cannot do is put "opened" and "resolved" in one mail (6.7). Confirm that is acceptable. | A true mixed digest needs an engine change. |
| OD-9 | **Importance flag.** Recommended: `Importance: high` only on critical alarms (an opened, flapping or repeat mail whose highest severity is critical), on by default, switchable per channel. | Outlook shows a red exclamation mark; some spam filters score priority headers slightly. |
| OD-10 | **Secret expiry.** An Entra client secret expires (at most 24 months). When it does, mail stops, with nobody told by mail. Decide who rotates it and when; we add an optional "secret expires on" date to the channel and a warning in the UI (7.3). | The most likely cause of a silent outage in month 7, 13 or 25. |
| OD-11 | **Gmail / Google Workspace now?** Recommended: no new code. It works today over SMTP with an app password (9.4); OAuth for Gmail is not worth building now. | Keeps scope down. |
| F-7 | **Verification help.** Real-client checks (Outlook desktop, Outlook web, Gmail, Apple Mail) and a real Exchange Online tenant or on-prem Exchange need you or a colleague. Exactly what to hand over or run is in section 10.2. | We cannot reach Exchange or open Outlook from here. |
| OD-12 | **Dead deliveries are not replayed.** A permanent error (wrong secret, mailbox not found) marks a delivery `dead` after one try, as SMTP 535 does today (`ch_email.go:117-119`, `engine.go:547-548`). After you fix the credential the alarms that were dead are not resent. Acceptable, or do you want a "retry dead deliveries of the last hour" button? | A fix-after-an-hour scenario loses the first mails. Not built by default. |

---

## 2. Decision table

| # | Decision | Recommendation | Owner must confirm |
|---|---|---|---|
| D1 | Keep SMTP (none / starttls / tls) | Keep unchanged; it stays the default transport (`transport` empty or `smtp`). | no |
| D2 | SMTP auth mechanisms | Add `authMechanism`: `auto` (default, picks PLAIN then LOGIN from the server's AUTH list), `plain`, `login`. Add `xoauth2` in release 3 (Exchange Online SMTP with OAuth). Reject OAUTHBEARER (Exchange does not offer it), CRAM-MD5, NTLM, Kerberos/GSSAPI. | no |
| D3 | Exchange Online / Microsoft 365 | New transport `graph`: Microsoft Graph `POST /users/{from}/sendMail` with OAuth2 client credentials, **sending the complete MIME message** (so the plain-text part, headers and threading survive; the JSON form carries one body only). | OD-1, F-1, OD-2, F-2 |
| D4 | Exchange on-premises | SMTP only: authenticated submission on the Client Frontend connector (587, STARTTLS, basic auth) or anonymous relay on a dedicated Receive connector limited to the monitor's IP. **EWS is not built** (rejected, 4.3). | OD-1 |
| D5 | Exchange Online over SMTP | Documented as an alternative only (runbook 9.2); XOAUTH2 code in release 3 because it reuses the Graph token code. SMTP basic auth for Exchange Online is on the way out (4.7). | no |
| D6 | Gmail / Workspace | Documentation only (app password over SMTP, or Workspace SMTP relay by IP). No Gmail API, no Gmail OAuth. | OD-11 |
| D7 | IMAP | Nothing in releases 1 to 3. Rejected: Sent-folder APPEND, acknowledge-by-reply. Optional later (release 4): bounce and end-to-end canary detection, read-only, with the threat model in section 5. | OD-7 |
| D8 | Wide layout | New renderer `layout: "wide"` (760 px container, two-column facts, per-alarm table, summary strip), selected per channel; `compact` (today's card) stays and is the value for stored channels. | OD-4 |
| D9 | Plain-text part | New `EmailText` for the wide layout; complete without the HTML. `Text()` stays untouched (Telegram fallback and goldens). | no |
| D10 | Images / charts / health summary | None. HTML only, no images, no CID attachments, no service-health summary. Counts per severity (already in `Message.Counts`) are shown as text chips. | no |
| D11 | Digest | Use the existing grouping (`groupWaitSeconds`); wide layout renders up to 25 alarms in a group (email only; `MaxListed` stays 10 for the webhook). No mixed open/resolved digest. | OD-8 |
| D12 | Time zone | UTC in 1 and 2; optional per-channel IANA `timeZone` in release 2 (both local and UTC shown). | OD-6 |
| D13 | Threading and headers | Always: `Message-ID` on the From domain, `Auto-Submitted`, `X-Auto-Response-Suppress` (exist), `X-VDCM-Event/-Severity/-Delivery`, thread root `References` on single-alarm mails. Opt-in: stable subject (`subjectStyle: "thread"`). No `Precedence`, no `List-Id`; `Importance: high` for critical only. | OD-5, OD-9 |
| D14 | Recipients | `to` (kept, required), new `cc[]`, `bcc[]`, `replyTo`; at most 50 addresses in total; accepted recipients are delivered even if one is rejected (partial success, shown as a warning). | no |
| D15 | Config compatibility | Additive fields only, no migration; the type `email` is unchanged; `transport` empty means SMTP. | no |
| D16 | Secrets | `clientSecret` added next to `password`; write-only, encrypted with the same keyring, scrubbed from errors; `secretsSet` gains `clientSecret`. | no |
| D17 | Guard | Graph talks to fixed host names selected by `cloud`; the Guard stays strict: if `VDCM_MON_NOTIFY_ALLOW_HOSTS` is set the operator must add them (the error says so). No proxy support. | F-2, OD-3 |
| D18 | Test button | Same endpoint; answer gains an additive `detail` (steps, the server's actual reply, warnings, Graph request id). Web shows it in a panel, not a toast. A "test before save" endpoint is added in release 2. | no |
| D19 | Retry | 429 and `Retry-After` are honoured (engine change, small); Graph 400/401(after refresh)/403/404 and SMTP 5xx are permanent; network, 5xx, 408, 429, SMTP 4xx retry. | OD-12 |
| D20 | Secret expiry | Optional `secretExpiresAt` date on the channel, UI warning 30 days before and after, no automatic action. | OD-10 |

---

## 3. What exists (and gaps found while reading it)

### 3.1 Facts relied on

- **Sender** `internal/notify/ch_email.go`: `emailSender.Send` 31-64 (one connection, `MAIL`, `RCPT` per `To`, `DATA`); `connect` 66-103 (Guard dialer line 68, TLS config 74 with `TLSSkipVerify`, implicit TLS 75-82, STARTTLS 89-96 and "never silently dropped", `smtp.PlainAuth` only 97-101); `classify` 107-121 (5xx permanent, only the password is scrubbed); `subjectLine` 128-140 (control characters removed); `compose` 142-185 (headers 161-170: `Message-ID` is `<DeliveryID@host>` line 166, `Auto-Submitted` 168, `X-Auto-Response-Suppress: All` 169, `multipart/alternative` with QP parts 172-183 from `m.Text()` and `m.HTML()`).
- **Config and secrets** `channel.go`: `ChannelConfig` 59-79 (email fields 61-68), `ChannelSecrets` 83-89, `SecretsSet` 92-97, `Merge` 112-129, `values`/`scrub` 132-168, `ValidateChannel` email branch 202-239 (50 recipients, authentication refused with `security: none`, `subjectPrefix` 100 characters), `Factory` 283-292 (`HTTP` override 286-287 for tests that need TLS, `TelegramBase` 289 as the pattern for a test base URL, `Hostname` 291), `Factory.New` 310-327 (re-validates, so stored config is not trusted).
- **Dispatcher** `dispatch.go`: `Send` 53-86 decrypts, builds the sender, applies a 30 s timeout (66-71) and scrubs every error with the stored secrets (74-84, 500 characters, one line).
- **Guard** `guard.go`: `AllowHosts` 32, `CheckHost` 88-105 (allow-list applies to every channel host), `DialContext` 157-166 (check before resolve, connection-time IP check `Control` 141-151), `HTTPClient` 171-184 (no proxy 176, no redirects 182).
- **Engine** `engine.go`: grouping by (rule, channel, event) in `Flush` 428-477 and `bucket` 420-423; window starts with the first item (`pgstore.go:372-378`); `ReadyAt = now + groupWait` 311; reminders `Repeats` 363-416 (an acknowledged alarm gets none, 394); `deliverOne` 515-553: message built at **send time** (535, so `SentAt` is the attempt time), rate limit 530-534, permanent or one hour old means `dead` 547-548, back-off 550. `retry.go`: `Backoff` 16-28 (30 s doubling to 15 min), `MaxAge` 12, `limiters.wait` 43-70 (burst = per-minute/10, between 1 and 10), default 30 per minute `channel.go:171`.
- **Message model** `render.go`/`model.go`: `BuildMessage` 77-121 with `MaxListed = 10` (73) and `MaxPayloadAlarms = 100` (`model.go:205`); `AlarmLine` 46-70 (Place, Entity, Detail, DetailShort, Age, Duration, AgeText, DurationText, TimeText); `Text()` 208-248; `subjectFor` 466-520; times via `clockTS`/`shortTS` 359-374 in UTC.
- **HTML** `email_html.go`: `HTML()` 120-234 (600 px card, line 165; dark-mode `<style>` 158-159; bulletproof 48 px button 202-214; footer 217-229), `writeAlarmDetails` 238-265, `writeAlarmRow` 269-297, `txt`/`href` escapers 61-72.
- **Tests**: `email_test.go` fake SMTP server (lines 24-47; AUTH PLAIN only), `TestEmailHeaderInjectionIsNeutralised` 362, `email_html_test.go` `TestEmailHTMLProperties` 70-110 (no `<img`, no `url(`, one `<h2`, the only web addresses are the message's links, ≤ 60 KB), `TestEmailMultipartSizes` 208, `email_golden_test.go` (goldens `{opened,resolved,repeat,flapping,grouped,grouped-mixed,backup,test}.html` plus `subjects.txt`).
- **API and UI**: `http.go` `sendTest` 380-403, `testChannel` 405-412, `auditView` 203-207 (no secrets, only `secretsSet`), `buildChannel` 258-; `API_SPEC.md:911-913` (channel endpoints), `:939` (email row), unknown keys are refused (`API_SPEC.md:935`); `web/src/api/notifications.ts:26-47` (`SmtpSecurity`, `ChannelConfig`, `SecretsSet`), `web/src/features/notifications/channelForm.ts` (validation mirrors the server), `ChannelDialog.tsx:111-146` (email fields), `ChannelsPanel.tsx:92-103` (test result is a toast).
- **Operations**: `OPERATIONS.md:306-308` (`VDCM_MON_NOTIFY_ALLOW_LOOPBACK`, `_BLOCK_PRIVATE`, `_ALLOW_HOSTS`); the image has `ca-certificates` and `tzdata` (`deploy/docker/Dockerfile:34`), which Graph TLS and an IANA `timeZone` need.

### 3.2 Gaps found in the existing email channel (fixed in this design)

| # | Gap | Where | Effect | Fix |
|---|---|---|---|---|
| G1 | The SMTP client never says `EHLO <name>`; Go's `smtp.NewClient` uses `localhost`. | `ch_email.go:83` | Some relays and Exchange anti-spam logic dislike `localhost` (confidence medium). | `heloName` config, default the host part of the From address or `Factory.Hostname`. |
| G2 | `Message-ID` domain is `vdcm-monitor` (not a fully qualified name, `Factory.Hostname` is not set anywhere in `cmd`). | `ch_email.go:147-149,166` | Spam scoring (rules about a non-FQDN Message-ID id domain), and no hint where the mail came from. | Use the From domain. Update the test that pins `@vdcm-monitor` (`email_test.go`, TestEmailPlainDelivery). |
| G3 | One rejected recipient fails the whole mail, and a 5xx makes it permanent for everybody. | `ch_email.go:48-50` | A mistyped or departed address (Exchange: `550 5.1.10 RESOLVER.ADR.RecipientNotFound`) silences the NOC. | Continue with accepted recipients; fail only if none is accepted; report rejected ones as a warning. |
| G4 | Authentication is PLAIN only. | `ch_email.go:98` | Servers that advertise only LOGIN fail (older Exchange connectors, some relays). | `authMechanism` (D2). |
| G5 | TLS trust is verify-or-skip. An internal CA (AD Certificate Services, typical for on-prem Exchange) cannot be trusted without turning verification off. | `ch_email.go:74` | Operators will tick "accept a self-signed certificate" and lose server identity checking. | `tlsCaPem`: extra trusted CA certificates for this channel, public data, not a secret. |
| G6 | `classify` scrubs only the password; no hint texts for the common Exchange refusals. | `ch_email.go:107-121` | "535 5.7.3 Authentication unsuccessful" says nothing about the cause. | Extend with `scrubber` and hints (8.4). |
| G7 | The channel can only be tested after it is saved. | `http.go:405` | Graph setup is trial and error (consent and policy delays). | `POST /notification-channels/test-draft` in release 2 (7.5). |
| G8 | No `Reply-To`, no `Cc`/`Bcc`. | `compose` 142-185 | Replies go to the monitor's mailbox, which nobody reads. | D14. |
| G9 | At-least-once: if the server accepts DATA but the final acknowledgement is lost, the retry sends a second mail with the same Message-ID. | `ch_email.go:59-62` | A duplicate; Gmail removes same-ID duplicates, Outlook does not. | Known and accepted (as for every channel); documented. |
| G10 | `SendInfo` carries only an HTTP status; the server's reply is lost. | `channel.go:35` | The operator cannot see "250 2.6.0 ... Queued mail for delivery", which is what an Exchange admin needs to trace the mail. | Additive `SendInfo` fields (7.5). |

---

## 4. Transports

### 4.1 SMTP (kept, hardened)

Unchanged behaviour: `security` none | starttls | tls; authentication refused over `none`; STARTTLS never silently skipped; Guard dialer; 5xx permanent.

Added (all optional; absent means today's behaviour):

- **`authMechanism`**: `""`/`auto`, `plain`, `login`, `xoauth2` (release 3). `auto` reads the server's `AUTH` extension after TLS and picks PLAIN, else LOGIN; if the server advertises neither, the error says which mechanisms it offered. LOGIN is a short custom `smtp.Auth` (about 25 lines); Go's `smtp.PlainAuth` refuses to send a password without TLS except to localhost and our own validation already refuses it (`channel.go:234-236`), so the same rule is kept for LOGIN.
- **`heloName`** (G1), **`tlsCaPem`** (G5, PEM, at most 32 KB, parsed on save, must contain at least one certificate, added to the system pool, never replaces it), **`returnPath`** (envelope sender; default the From address; useful when bounces should go to a monitored mailbox).
- Partial recipient acceptance (G3). `SIZE` extension respected: if the server advertises a maximum and the message is larger, permanent error "message is N bytes, the server accepts M".
- The compose step moves out of the sender (a pure `buildMIME(msg, opts) → (bytes, envelope)` function) so Graph sends exactly the same bytes (4.2). No behaviour change in that refactor; the existing tests and a new MIME golden prove it.

Rejected mechanisms and why: **CRAM-MD5** (weak, needs a plaintext-equivalent secret on the server, rarely offered), **NTLM and Kerberos/GSSAPI** (Exchange "Integrated Windows authentication" on a Receive connector; no standard-library support, a dependency and a domain-joined host for a niche; basic auth over STARTTLS or anonymous relay cover on-prem), **OAUTHBEARER** (Exchange Online uses XOAUTH2, not OAUTHBEARER; Gmail supports both but is out of scope, D6).

### 4.2 Microsoft Exchange Online / Microsoft 365: Graph `sendMail`

Why Graph and not SMTP for Exchange Online: SMTP AUTH with a password is being phased out (4.7), SMTP with OAuth needs several Exchange-side steps (9.2), Graph needs one app registration and one permission, and the HTTP client, Guard and retry machinery already exist (`Factory.client`, `channel.go:301-306`).

**Request.** `POST https://graph.microsoft.com/v1.0/users/{from}/sendMail` with `Authorization: Bearer <token>`, `Content-Type: text/plain`, body = base64 of the complete RFC 5322 message (the same bytes the SMTP transport sends). Graph accepts a MIME message here (outside knowledge, confidence medium-high; Microsoft documents "send a message in MIME format" for `sendMail`; limit about 4 MB of base64, our message is under 150 KB). Answer: `202 Accepted`, empty body, no message id.

Why MIME and not the JSON form: the JSON `message` has a single `body` (HTML **or** text), so the required plain-text part is lost, and custom headers are limited to `x-` names (so `Auto-Submitted`, `References`, `In-Reply-To` cannot be set; confidence medium). MIME keeps `multipart/alternative`, the threading headers, `Auto-Submitted`, `Importance` and `Reply-To` identical to the SMTP path, and means one renderer and one set of goldens for both transports.

Things MIME mode makes uncertain, to be settled by the first real-tenant test (10.2, T1):

1. Whether Exchange Online keeps our `Message-ID`, `In-Reply-To` and `References` (it may rewrite `Message-ID`). If it rewrites them, threading by References still works only if References survive; otherwise `subjectStyle: "thread"` (same subject) is the only threading and we document that.
2. Whether `Bcc` recipients are read from a `Bcc:` header in the MIME (we include a `Bcc:` header for Graph only; the SMTP path keeps Bcc out of the headers and in the envelope).
3. Whether the message is saved to Sent Items. We expect yes by default. The JSON form has `saveToSentItems`; with MIME there is no place for it, so `saveToSentItems: false` is **not offered in release 2**; if the owner needs it, we add a JSON-mode fallback (HTML only, documented as such). Mark: owner decision if it turns out to matter.

**Authentication.** OAuth 2.0 client credentials (outside knowledge, confidence high): `POST https://login.microsoftonline.com/{tenantId}/oauth2/v2.0/token`, form `grant_type=client_credentials`, `client_id`, `client_secret`, `scope=https://graph.microsoft.com/.default`. Answer `{access_token, expires_in, token_type}`; a token lives about an hour (60 to 90 minutes is typical; we use `expires_in`).

**Token cache.** One process-wide cache (`Factory.Tokens`, a pointer, because `Dispatcher.Send` builds a new sender for every send, `dispatch.go:58-65`, so a per-sender cache would never hit). Key: `cloud|tenantId|clientId|sha256(clientSecret)`, so a changed secret or tenant misses. Value: token and a monotonic expiry (`expires_in` minus 5 minutes, at least 60 s). `singleflight` so eight workers do one refresh. A `401` from Graph drops the entry and retries **once** inside the same attempt. Local clock skew does not matter for client-secret credentials because the lifetime is relative; it would matter for certificate credentials (a later option). No negative caching: the engine's back-off already spaces retries.

**Identity and limits.** `{from}` is the mailbox address (UPN or primary SMTP address), path-escaped, and validated to contain none of `/ ? # % \` space or control characters (path injection). The MIME `From` is the same mailbox. Graph/Exchange Online limits to design around (outside knowledge, confidence medium): about 30 messages per minute per mailbox, 10,000 recipients per day per mailbox, 4 concurrent requests per mailbox, 429 with `Retry-After` when throttled. The existing per-channel limiter (default 30 per minute, burst 3, `retry.go:54-61`) already matches the per-minute figure; see 8.6 for the daily figure and storms.

**Sovereign clouds.** `cloud` is an enum, never a URL: `global` (`login.microsoftonline.com`, `graph.microsoft.com`), `usgov` (`login.microsoftonline.us`, `graph.microsoft.us`), `china` (`login.chinacloudapi.cn`, `microsoftgraph.chinacloudapi.cn`). Confidence medium on the exact China and US names; the unit test pins them and the runbook tells the owner to confirm against Microsoft's national-cloud page. A free-form authority is rejected on purpose: the client secret is posted to it, so a typo or a malicious value would send the secret to a stranger (8.5). GCC (not High) uses the global endpoints.

**Errors** are mapped to text in 8.4 and to retry classes in 8.1.

### 4.3 Exchange on-premises (2016, 2019, Subscription Edition)

Recommended and sufficient: SMTP, no new transport. Two supported shapes (outside knowledge, confidence high for the connectors' existence, medium for every default; the runbook tells the Exchange admin to follow Microsoft's current documentation):

1. **Authenticated submission.** The default "Client Frontend <server>" Receive connector listens on 587, offers STARTTLS (the server certificate, often from an internal CA, hence `tlsCaPem`) and accepts basic authentication. The monitor uses `transport: smtp`, `security: starttls`, a mailbox user name and password (`authMechanism: auto` picks LOGIN or PLAIN). The authenticated user must be allowed to send as the From address (From equals that mailbox, or the user has Send As on it), else `550 5.7.60 SMTP; Client does not have permissions to send as this sender`.
2. **Anonymous relay by source IP.** A dedicated Receive connector (Frontend Transport role, port 25 or a custom port) whose `RemoteIPRanges` is only the monitor's address, with `PermissionGroups AnonymousUsers`. For internal recipients nothing more is needed; for external recipients the `Ms-Exch-SMTP-Accept-Any-Recipient` extended right must be granted to the anonymous account on that connector. No user name or password in the monitor (`username` empty, `security: starttls` or `none` on a closed network). A recipient that is a distribution group with "require sender authentication" rejects anonymous mail (`5.7.133`/`5.7.134`, confidence medium); use a group that accepts mail from outside the connector's sender, or authenticate.

**EWS: rejected.** (a) EWS in Exchange Online is being switched off: enforcement from 1 October 2026 (disabled by default per tenant, an `EWSAllowedAppIDs` allow-list for exceptions) with the final removal planned for 1 April 2027 (web search on 2026-11-18 of the Message Center item MC1227454, confidence medium-high; exact dates should be re-read in the tenant's Message Center). Building a new EWS client on 2026-11-18 means building something Microsoft retires for the cloud half of our users. (b) On-premises EWS continues to exist, but sending through it gives nothing SMTP does not, except a Sent Items copy, which no one asked for. (c) It is SOAP/XML with NTLM/Negotiate/basic authentication, no good library in Go, and a large test surface. Verdict: not built; on-prem uses SMTP, online uses Graph. Revisit only if an on-prem Exchange has SMTP blocked by policy and the owner says so.

**Hybrid** (mailboxes in Exchange Online, mail flow through on-prem): the monitor can still use Graph for an Exchange Online mailbox, or the on-prem relay; do not mix a From mailbox that lives on-prem with Graph (Graph answers `404 MailboxNotEnabledForRESTAPI` or `ErrorInvalidUser`).

### 4.4 Exchange Online over SMTP with OAuth (release 3, optional)

For organisations that forbid application mail-sending through Graph but allow SMTP: `transport: smtp`, host `smtp.office365.com`, port 587, starttls, `authMechanism: xoauth2`, plus `tenantId`, `clientId`, `clientSecret` and the same token cache with scope `https://outlook.office365.com/.default`. Operator-side it needs the `SMTP.SendAsApp` permission, a service principal registered in Exchange and FullAccess on the mailbox plus SMTP AUTH enabled for it (outside knowledge, confidence medium; 9.2). It costs about 100 lines on top of release 2 because the token source is shared, and is worth building only if somebody needs it. XOAUTH2 failure replies are a base64 JSON status; we decode it for the message and scrub the token.

### 4.5 Gmail / Google Workspace

Works today and needs no code (outside knowledge, confidence medium): `smtp.gmail.com`, 587, starttls, user name = the full address, password = an **app password** (requires 2-Step Verification; Workspace administrators can disable app passwords; Google no longer accepts the ordinary account password for SMTP clients). Gmail rewrites the From address to the authenticated account unless the From is a verified alias. Alternative for Workspace: the SMTP relay service (`smtp-relay.gmail.com`, authorised by the monitor's IP or by sign-in, set up in the Admin console). Sending limits are per account per day (about 500 recipients consumer, about 2000 Workspace, confidence medium). The Gmail API and XOAUTH2 for Gmail need a per-user consent flow (browser redirect, refresh token); that is a feature of its own and is not built (OD-11).

### 4.6 Other zero-code options worth a line in the runbook

- **Microsoft 365 Direct Send / connector-based relay** (port 25 to the tenant's `*.mail.protection.outlook.com` MX host): no credentials, for internal recipients, sender authorised by IP and SPF; may be blocked by the tenant (`RejectDirectSend`, confidence medium) and by outbound port 25 filtering. Works with the current code (`security: starttls` or `none`, no user name). Not recommended as the main path because it is exactly what Microsoft is steering tenants away from.
- **Azure Communication Services Email** has an SMTP endpoint with Entra-app-based credentials; works over the current SMTP code (confidence low-medium on the details).
- **Mailpit / MailHog** for development: already in `ARCHITECTURE.md` (the dev compose profile) and works with `VDCM_MON_NOTIFY_ALLOW_LOOPBACK`.

### 4.7 What is known, what is not (outside knowledge, 2026-11-18)

| Claim | Source and sureness |
|---|---|
| Exchange Online SMTP AUTH **Basic auth** retirement was first planned for 2025, then 1 March to 30 April 2026; on 27 January 2026 Microsoft put the removal **on hold**: Basic auth stays unchanged until December 2026, then new tenants have it off by default and a final date is to be announced in the second half of 2027. OAuth is the supported method; Basic stays possible only if an administrator re-enables it. | Web search on 2026-11-18 of Message Center MC786329 and summaries. **Medium**: I read secondary summaries, not Microsoft's own pages, and one detail (new tenants) was marked secondhand. Re-read MC786329 in your tenant before committing. Either way the direction is clear: do not build the product on SMTP Basic auth to Exchange Online. |
| Microsoft says that if Basic auth must be used to send via Exchange Online the options are High Volume Email, Azure Communication Services Email, or an on-prem Exchange in a hybrid. | Same search, medium. |
| **EWS in Exchange Online**: disabled by default from 1 October 2026 per tenant, `EWSAllowedAppIDs` allow-list, final shutdown 1 April 2027; Graph is the replacement. On-premises Exchange keeps EWS. | Web search of MC1227454 and Exchange Team blog summaries, **medium-high**. |
| Client-credentials flow, the token endpoint shape and `.default` scope, `sendMail` returns 202, application permission `Mail.Send` sends as any mailbox unless restricted. | Standard Microsoft identity platform behaviour, **high**. |
| `sendMail` accepts base64 MIME with `Content-Type: text/plain`. | **Medium-high**; confirmed only by test T1. |
| ApplicationAccessPolicy restricts an app to a mail-enabled security group's mailboxes; Microsoft is moving to "RBAC for Applications in Exchange Online" (service principal plus management scope). Both exist in late 2026; which one is preferred in the tenant, and how long a change takes to apply (up to about an hour for the policy), need the Exchange admin. | **Medium**. The runbook gives both and says to check Microsoft Learn. |
| Exchange 2016 and 2019 left support in October 2025; Exchange Server Subscription Edition is the supported on-prem version. | **Medium-high**. Does not change the design (SMTP). |
| Exact Receive connector defaults, enhanced status codes and the mapping in 8.4. | **Medium**; shown as hints next to the server's own reply, never instead of it. |

---

## 5. IMAP: what it could mean and what is worth building

IMAP reads mailboxes. Sending does not need it. Possible meanings, with the verdict for each:

| Meaning | Value | Cost and risk | Verdict |
|---|---|---|---|
| **A. "A normal SMTP/IMAP mail server"**: the owner lists both because mail-client account dialogs ask for both. | The only thing needed is SMTP. | none | **This is the likely meaning. Build nothing for it (OD-7 asks the owner to confirm).** |
| **B. Copy each sent mail into a Sent folder (IMAP APPEND).** | Low. Graph saves to Sent Items; Exchange Online and Gmail normally save mail submitted over authenticated SMTP to the sender's Sent folder (medium); on-prem anonymous relay has no mailbox. The delivery log already records every send. | New dependency (Go has no IMAP client in the standard library; a third-party module is needed), a second credential, a second failure mode after the mail was already sent (an APPEND failure must not retry the send). | **Rejected for releases 1 to 3.** Reopen only if the owner shows a server that does not keep a copy and wants one. |
| **C. Bounce / NDR detection**: SMTP "250 accepted" means handed over, not delivered; a bad address or a full mailbox comes back minutes later as a bounce to the return path. | Medium-high for a monitoring system: it is the only way to learn that "sent" was not "received". | Needs a read-only poller of one mailbox; parses untrusted MIME; a second credential. Threat model below. | **Later (release 4), optional, IMAP only, read-only.** Not before releases 1 to 3 have run in the lab. |
| **D. End-to-end canary** (same poller): the monitor sends itself a test mail every N hours and checks it arrives. | High: proves the whole path (relay, filtering, mailbox) works before an incident. | Same poller as C. | **Release 4 together with C**, or never. A cheaper first step: show "last success / consecutive failures" per channel in the UI and as a metric (release 2). |
| **E. Acknowledge by reply.** | Looks convenient. | The From header is forgeable; a reply is attacker-controlled text; an ack must be authenticated and authorised; auto-replies and out-of-office messages create loops; the one-click ack link variant is worse because link scanners (Defender Safe Links and similar) fetch links and would acknowledge alarms. | **Rejected.** The mail already has a deep link to the alarm in the UI where the user signs in and acknowledges; a read-only link is safe to scan. Never put an action behind a mail link. |

**Threat model for C/D if built (release 4).** Assets: the mailbox credential (read-only role, a dedicated mailbox, Graph variant would need `Mail.Read`, which as an application permission reads every mailbox unless policy-restricted, so only the IMAP variant is proposed), the delivery records. Attacker: anyone who can send mail to the bounce mailbox. Controls: (1) the poller never acts on a message except to **annotate** a delivery whose id it recognises: the bounce must quote our `Message-ID` (`<UUID@domain>`, unguessable) or `X-VDCM-Delivery` in the returned headers; unknown messages are ignored, never replied to; (2) no replies, no forwarding, no command parsing, no links followed; (3) MIME parsing with limits (message ≤ 256 KB, nesting depth ≤ 8, parts ≤ 20, time limit, never open attachments); (4) read-only: `EXAMINE`, `FETCH`, flag as seen at most; no `STORE \Deleted`, no `EXPUNGE`; (5) TLS required, the Guard dialer, the same secret handling; (6) a spoofed bounce can at worst mark a delivery "bounced" (an annoying warning, no action), and the check of our own id keeps even that rare; (7) one poller per mailbox with a lock, polling interval 1 to 5 minutes, bounded batch. Result: delivery gets `note = "bounced: 5.1.10 recipient not found"` and the channel shows a warning; the status stays `sent`.

---

## 6. Wide-screen email design

This is a second renderer, `layout: "wide"`, beside the phone-first card of `DESIGN_NOTIFICATIONS.md` (which stays as `compact`). Both are produced from the same `Message`; neither changes `Message`, `Title`, `Text()` or the webhook. The wide renderer adds only email-local presentation.

### 6.1 Inputs and where the code goes

- `email_wide.go`: `func (m Message) wideHTML(o emailOpts) string`; `email_text.go`: `func (m Message) emailText(o emailOpts) string`; `email_opts.go`: `emailOpts{ChannelName, Transport, ListMax (25), Loc *time.Location (release 2), PublicLink bool, RecipientCount int}` supplied by the sender, **not** stored in `Message` (a recipient list must never reach a renderer that prints it; Bcc is never printed anywhere).
- `BuildMessageN(deliveryID, p, baseURL, now, listMax)`; `BuildMessage` stays and calls it with `MaxListed`. A group of 14 alarms then lists up to 25 in the wide mail while the webhook still carries 10 (`API_SPEC.md` promises "at most 10").
- Everything shown derives from existing fields (`Name`, `Subject`, `EntityName`, `EntityNet`, `VDCMName`, `Services`, times); the reflection guard `render_model_test.go:321-330` keeps protecting the no-stream-ID rule and is extended to also scan the HTML and text of every golden for the sample stream IDs the fixtures carry.

### 6.2 Skeleton (all variants)

Container: `<table width="760" ... style="width:100%;max-width:760px">` inside a full-width page table with `bgcolor` and `class` for the dark-mode block. Outlook honours the `width` attribute and ignores `max-width`; other clients honour the style, so the card is exactly 760 px in Outlook desktop and fluid up to 760 px elsewhere. Rows, top to bottom:

1. **Band** (`bgcolor` in the severity colour, resolved green, test blue, as `bandFor` `email_html.go:45-58`): left the event word ("ALARM OPENED") and the product; right the severity pill with a text word (never colour alone); below, one `<h2>` with the alarm name (24 px) or "14 × Output bitrate zero"; below that the counts chips for groups (text: "3 Critical · 5 Major · 6 Minor").
2. **Summary strip** (light grey, two cells, `width="62%"` and `width="38%"`; stacked on narrow screens by a media query, two cells where media queries are ignored):
   - left "What happened": one sentence generated from facts, e.g. "SRT input link lost on vdcm-lab-1 › SRT input 1, affecting 3 services. Open since 11:53 UTC (7 min ago)." Resolved: "Resolved after 6 min. It was open 11:53 to 11:59 UTC." Flapping: "This alarm keeps opening and clearing." Repeat: "Still open for 1 h 20 min." The text never invents a cause.
   - right "Next step" and the button: a fixed sentence per event ("Open the alarm to see what is affected and acknowledge it." / "No action needed." / "Acknowledge the alarm to stop these reminders." (the engine sends no reminders for an acknowledged alarm, `engine.go:394`)). **No per-alarm remediation text** is generated: the system has no runbook data. A later `runbookUrl` on the rule could add a second link (not in this design).
   - the button is the existing bulletproof pattern (`<td bgcolor>` + block `<a>`, 44 px) and is present only when there is a link.
3. **Facts**, single alarm: a two-column fact table (each cell has a muted label above the value): row one Where | Services; row two Since | Age or Duration; row three, full width, the detail in full in italics with the left rule (as `writeAlarmDetails`, `email_html.go:261-263`). Labels 12 px, values 15 px.
4. **Alarm table**, groups: header row (grey `bgcolor`), then one row per alarm, zebra `bgcolor`, the first cell a 4 px bar in the severity colour.

   | Column | Width | Content |
   |---|---|---|
   | (bar) | 4 | severity colour |
   | Severity | 84 | text pill, e.g. "MAJOR" on its colour |
   | Alarm | 190 | name, bold, a link to the alarm when there is one |
   | Where | 190 | `Place` ("vdcm › entity (net :34004)") |
   | Services | 120 | `servicesText` (up to 3 and "and N more") |
   | Since | 70 | `11:53 UTC` (date added when not the day of sending) |
   | Age / lasted | 58 | "7 min" opened; "lasted 6 min" for a resolved one |

   A second line under a row (full-width cell, italic, `DetailShort`) for backup alarms. When all alarms share one name (the header says "14 × name") the Alarm column is dropped and Where gets its width, as the compact layout already collapses (`email_html.go:149`). With more than 10 alarms the rows are grouped under severity sub-headers ("Critical (3)") and a final row says "+ N more" with a link to the alarm list. At most 25 rows (`ListMax`).
5. **Footer**: left "Rule: Critical to NOC · Channel: NOC email · Ref a1b2c3d4" (the first 8 characters of the delivery id, quotable to an administrator); right "Sent 12:00 UTC" (release 2: local time first and UTC); then the product name and "Times are UTC" (or the zone). Test mail only: a small table "Transport: Microsoft Graph · Sender: <from> · Recipients: 3 · Layout: wide · Link: configured / **missing: set the public address**" (recipient **count**, never addresses).

### 6.3 Variants

| Variant | Differences from the skeleton |
|---|---|
| Opened (single) | skeleton; band in the severity colour |
| Opened with backup detail (`Category == "redundancy"`) | detail row shows `Detail` in full (as `showsDetail`, `render.go:425`); subject carries the leg (`subjectFor`) |
| Resolved | green band, pill "Was Major", "Lasted 6 min" in large type in the summary, facts show "Opened 11:53 UTC → Resolved 11:59 UTC" |
| Repeat | band keeps severity, event word "STILL OPEN", summary "Still open for 1 h 20 min", next step mentions acknowledging stops reminders. The payload has no reminder counter, so no "reminder 3 of n" (it would need a payload change; not proposed) |
| Flapping | event word "FLAPPING", summary sentence, otherwise as opened |
| Test | blue band, no pill, the transport table above, no alarm table |
| Group, one name | header "14 × name", table without the Alarm column |
| Group, mixed | header "Critical · 14 alarms", counts chips, table with sub-headers per severity |
| Digest | a group whose rule has a long `groupWaitSeconds`: the summary adds "Collected 11:42 to 11:52 UTC" from the earliest and latest `OpenedAt` (no engine change) |
| Resolved group | green band, table shows "lasted" per row |
| No link | no button, summary says nothing about opening; footer is unchanged |

### 6.4 Plain-text part (`emailText`)

Complete without the HTML, wrapped at 78 columns except URLs, sections in the same order as the HTML:

```
MAJOR - SRT input link lost

WHAT HAPPENED
SRT input link lost on vdcm-lab-1 > SRT input 1, affecting 3 services.
Open since 11:53 UTC (7 min ago).

NEXT STEP
Open the alarm to see what is affected and acknowledge it.
https://monitor.example.com/alarms?alarm=...

DETAILS
Where:     vdcm-lab-1 > SRT input 1
Services:  News HD, Sports 2, Weather
Since:     11:53 UTC (7 min ago)
Detail:    <full detail when there is one>

--
Rule: Critical to NOC | Channel: NOC email | Ref a1b2c3d4
Sent 12:00 UTC (times are UTC) | Service Health Monitor
```

Groups list one block per alarm (name, severity, where, services, since, age, link) and a final "... and N more" line. It is a separate function: `Text()` (`render.go:208-248`) is the Telegram fallback and is pinned by `testdata/*.txt`; it must not change. Plain text uses ASCII separators where the existing text uses `›`; both are valid UTF-8 (the part is `charset=utf-8`, QP, `ch_email.go:174-176`).

### 6.5 Dark mode and Outlook (Word engine) safety

Dark mode: keep the proven approach (white card, dark text, `color-scheme` meta, a `prefers-color-scheme: dark` block, `email_html.go:155-159`) and add the attribute selectors Outlook web and new Outlook use for their own dark mode (`[data-ogsc]` for text, `[data-ogsb]` for backgrounds; confidence medium). The coloured band keeps white or dark text chosen for contrast on its colour (as `bandFor`), which survives automatic "partial inversion" because only light-on-dark swaps are made. Severity is always also a **word**, so colour changes cannot hide it.

Outlook desktop (Word engine) rules, enforced by the lint test in 10.1: tables only, each with `role="presentation" cellpadding="0" cellspacing="0" border="0"`; colour on `bgcolor` attribute **and** inline `background`; padding on `<td>`, never on `<div>`/`<p>`/`<a>`; fixed `width` attributes on columns; `line-height` with `mso-line-height-rule:exactly` where height matters; no `display:flex|grid`, `position`, `float`, `calc()`, `var()`, `rgba()`, `background-image`, `@font-face`, `<svg>`, `<video>`; `border-radius` allowed as decoration only (Outlook shows square corners); the button is a table cell with `bgcolor` and a block `<a>` (no VML, "VML-free"); `<!--[if mso]>` conditional comments are **not** used, so there is nothing to keep in sync. Fonts: the system stack of `emailFont` (`email_html.go:14`), 13 px minimum.

### 6.6 Headers, subject and threading

Headers added to `buildMIME` (all values from enums or UUIDs, one line, through a single `hdr()` helper that refuses CR, LF and other controls):

| Header | Value | Why |
|---|---|---|
| `Message-ID` | `<DeliveryID@fromdomain>` (was `@vdcm-monitor`) | stays the same on every retry of one delivery; FQDN domain (G2) |
| `Auto-Submitted: auto-generated`, `X-Auto-Response-Suppress: All` | exist (`ch_email.go:168-169`) | stops out-of-office loops |
| `X-VDCM-Delivery`, `X-VDCM-Event`, `X-VDCM-Severity` | delivery id, `open`, `critical` | lets Outlook/Exchange rules filter and colour by header; no stream data |
| `References` and `In-Reply-To` | `<alarm.ALARMID@fromdomain>` on single-alarm mails | a stable thread root: open, repeat, flapping and resolved mails of one alarm share it. The first mail also carries it, so all of them reference the same id even though no mail has that Message-ID |
| `Importance: high`, `X-Priority: 1` | critical and event is open, repeat or flapping | OD-9 |
| `Reply-To` | channel's `replyTo` | G8 |
| `List-Id`, `Precedence: bulk` | **not set** | `Precedence: bulk` and mailing-list headers make some filters treat an alarm as bulk mail; the mail is machine-generated but not bulk |

**Threading honestly.** Apple Mail and Thunderbird thread by `References`. Gmail threads when the references match **and** the subject matches (ignoring `Re:`); Outlook desktop groups mainly by normalised subject (confidence medium on all three; check T3 in 10.3). The present subjects change between the opened mail (`MAJOR · name`) and the resolved one (`RESOLVED · name (6 min)`, `render.go:466-520`), so in Gmail and Outlook they will **not** thread today, and cannot without changing the subject. Hence the choice:

- `subjectStyle: "status"` (default, today's subject, "RESOLVED" first in the list): no conversation in Gmail/Outlook, threads in Apple Mail.
- `subjectStyle: "thread"`: the first mail `MAJOR · name`; every later mail of the same alarm `Re: MAJOR · name`; the state is in the band and the preheader, which Gmail and Outlook show as the conversation's latest snippet. Limitation: if the severity changed between open and resolve the subjects differ and the thread splits; a group never threads.

Subject length stays at most 100 characters (`subjectFor`); the channel prefix is kept (`subjectLine`).

### 6.7 Digest versus the existing grouping

What exists: items of one (rule, channel, event) collect in a window that starts with the first item and ends `groupWaitSeconds` later (0 to 3600, `http.go:525-526`), then become one delivery with up to 100 alarms (`engine.go:428-477`, `model.go:205`). That **is** a digest of one rule per N minutes. What it cannot do: mix events (opened and resolved are separate buckets, `engine.go:420-423`, and an `EventCleared` is only sent for an alarm the rule announced, `engine.go:302-304`) and it lists only `MaxListed` alarms. The design therefore:

1. Adds nothing to the engine for digests.
2. Lets the wide mail list 25 alarms (6.1) and groups rows by severity.
3. Documents the recipe: a rule "Digest, minor and below" with `groupWaitSeconds` 600 and `notifyOnResolve` off; a separate critical rule with 0 to 30 s. The rule dialog gets plain-language presets for the wait ("at once", "30 seconds", "5 minutes", "15 minutes", "1 hour") in release 2, a label change only.
4. Rejects a "mixed open/resolved digest": it would need a bucket without the event, per-alarm events in `DeliveryPayload`, and new semantics for dedupe and repeats. Revisit if the owner asks (OD-8).

### 6.8 Images, charts and a health summary: none

Decision: no images, no CID attachments, no service-health summary. Reasons: (a) Outlook, Gmail and others block remote images by default, and inline CID images appear as attachments in some clients and as nothing in others; (b) a chart needs a rendering engine and metric data at send time, adds failure modes to a retried send, and is stale the moment it is read (the link opens the live UI); (c) every extra part raises size (Gmail clips about 102 KB) and spam score; (d) a "service health summary" needs a database read inside the sender, coupling the notifier to the health model and making a retry show different numbers than the first try. The existing property test (`email_html_test.go:70-110`: no `<img`, no `url(`) keeps passing for the wide layout. Counts per severity are shown as text chips instead. Reopen only with a concrete owner request, as a separate design.

### 6.9 Time zone

UTC plus relative age, as today (`render.go:359-374`). Release 2 adds `timeZone` (IANA name, validated with `time.LoadLocation`; the image has `tzdata`, Dockerfile:34; the schedule feature already uses IANA names, `model.go:150`). It is applied **only in the email renderer** from `AlarmLine.Since`, `ClearedAt` and `Message.SentAt`, so `AlarmLine.TimeText` (shared with Slack, Teams and Telegram) is untouched. Display: "11:53 CET · 10:53 UTC" in the table and facts, "Sent 12:00 CET (11:00 UTC)" in the footer; the plain text the same. The subject never carries a time. Daylight-saving ambiguity is handled by Go's location rules; a golden covers a date across a change.

Public link missing: the test mail says so, and so does the channel's test result as a warning.

---

## 7. Config model, validation, API and web form

### 7.1 `ChannelConfig` additions (all `omitempty`, additive)

| Field | Applies to | Values | Default and meaning |
|---|---|---|---|
| `transport` | email | `""`, `smtp`, `graph` | empty = `smtp`; every stored email channel is unchanged. Can be changed by PATCH (a channel moves from SMTP to Graph without touching its rules). |
| `authMechanism` | smtp | `""`/`auto`, `plain`, `login`, `xoauth2` (release 3) | `auto` |
| `heloName` | smtp | host name | the From domain, else `Factory.Hostname` |
| `tlsCaPem` | smtp | PEM, at most 32 KB | none; extra trusted CAs, **not a secret** |
| `returnPath` | smtp | address | the From address |
| `tenantId` | graph, xoauth2 | GUID or domain name | required |
| `clientId` | graph, xoauth2 | GUID | required |
| `cloud` | graph, xoauth2 | `global`, `usgov`, `china` | `global` |
| `cc`, `bcc` | email | address lists | empty |
| `replyTo` | email | one address | none |
| `layout` | email | `compact`, `wide` | empty = `compact` (stored channels); the web form defaults a **new** channel to `wide` |
| `subjectStyle` | email | `status`, `thread` | `status` |
| `importance` | email | `auto`, `normal` | `auto` (high for critical) |
| `timeZone` | email | IANA name | UTC (release 2) |
| `secretExpiresAt` | graph, xoauth2, smtp with password | date | none; informational, drives the UI warning (OD-10) |

Unchanged: `host`, `port`, `security`, `username`, `from`, `to`, `subjectPrefix`, `tlsSkipVerify`, `rateLimitPerMinute`.

`layout` is justified only because the compact card is a shipped design and OD-4 asks for a safe rollout; once all channels are on `wide` and the owner agrees, `compact` can be retired in a later release. `importance` and `subjectStyle` are justified by OD-9 and OD-5.

### 7.2 `ChannelSecrets` additions

`ClientSecret string json:"clientSecret,omitempty"` next to `Password`. `SecretsSet()` gains `"clientSecret"`; `Merge`, `IsEmpty`, `values()` (so `scrub` removes it from every error, `dispatch.go:74`) are extended; the API's `secretsSet` object gains the key (additive; the web type `SecretsSet`, `notifications.ts:47`, gains it). Write-only like every secret: an omitted value keeps the stored one (`channel.go:109-111`), nothing returns the value, the audit view never contains it (`http.go:203-207`). The tenant id and client id are **not** secrets (Microsoft treats them as identifiers) and are returned and audited.

### 7.3 Validation (`ValidateChannel`, email branch `channel.go:202-239`)

Common: `to`, `cc`, `bcc` together at most 50 after case-insensitive de-duplication, each an address (`mail.ParseAddress`, no CR/LF/NUL, as `channel.go:226`), at least one `to`; `replyTo` one address; `layout`, `subjectStyle`, `importance` from their enums; `subjectPrefix` as today.

- **smtp** (`transport` empty or `smtp`): everything as today; plus `authMechanism` enum, `heloName` matches `hostRE`, `tlsCaPem` parses to at least one certificate and is at most 32 KB, `returnPath` an address; Graph fields must be empty ("not used by the SMTP transport"); `xoauth2` requires tenantId, clientId, clientSecret and refuses `security: none`.
- **graph**: `tenantId` required (GUID pattern or `hostRE`), `clientId` required (GUID), `clientSecret` required (stored or in the request), `from` required and a single address whose local part and domain contain none of `/ ? # % \` whitespace or controls, `cloud` enum; `host`, `port`, `security`, `username`, `password`, `tlsSkipVerify`, `authMechanism`, `heloName`, `tlsCaPem`, `returnPath` must be empty. The Guard is consulted for both fixed host names of the cloud (`CheckHost`), so a restrictive allow-list yields a message such as "host login.microsoftonline.com is not in the allowed host list: add login.microsoftonline.com and graph.microsoft.com to VDCM_MON_NOTIFY_ALLOW_HOSTS" (the text is added to the existing Guard error, not a bypass).
- `secretExpiresAt` a date not more than 5 years ahead.

`Factory.New` re-validates (`channel.go:311`), so a bad stored value stays a permanent error at send time.

### 7.4 API (`API_SPEC.md`)

- `:939` email row gains the new `config` keys and says `secrets`: `password` (SMTP), `clientSecret` (Graph, XOAUTH2).
- `secretsSet` example and the example at `:931` gain `clientSecret`.
- `POST /notification-channels/{id}/test`: the answer stays `{ok, error?, httpStatus?, durationMs, deliveryId}` and gains an additive `detail` (7.5). A new paragraph "Email transports" explains smtp and graph, the Guard allow-list names, and `layout`.
- New `POST /notification-channels/test-draft` (release 2), role E: body is a channel create/patch body (`{type, config, secrets, id?}`; with `id` the stored secrets are merged as in PATCH), sends the sample through the real sender **without saving anything**, records nothing in the channel list but writes the same delivery-log entry as a test (so it is visible), is rate limited to one call per 10 seconds per user, and answers like `/test`.
- Audit: `notification_channel.update` already logs before/after config and `secretsSet`; add a list of the secret **names** present in the request (`secretsChanged: ["clientSecret"]`, never values) so a rotation is traceable. `notification_channel.test` adds `transport` and `ok`.
- A "Layout" row in the "How the messages look" paragraph (`:951`) describing compact and wide.

### 7.5 Test result: show the server's actual answer

Additive `SendInfo` fields (`channel.go:35`): `Reply string` (the final server reply, scrubbed: for SMTP `250 2.6.0 <id> [InternalId=...] Queued mail for delivery`, for Graph `202 Accepted request-id <guid>`), `Steps []SendStep{Name, OK, Ms, Note}` (connect, starttls, auth with the mechanism used, each rcpt with its reply, data), `Warnings []string` (rejected recipients, missing public link, secret expiring). `sendTest` copies them into `testResult.detail`. The delivery log keeps `Reply` in the delivery's `Note` for email (release 2) so an Exchange admin can trace by it.

### 7.6 Web form (`ChannelDialog.tsx`, `channelForm.ts`, `api/notifications.ts`)

- A **Transport** selector at the top of the email block: "SMTP server" | "Microsoft 365 / Exchange Online (Graph)". It hides what does not apply:
  - SMTP: server, port, encryption, user name, password, authentication (Auto / PLAIN / LOGIN), "Trusted CA certificate (PEM)" textarea, HELO name under "Advanced", and the existing self-signed checkbox with a hint that the CA field is the better choice.
  - Graph: Tenant ID, Application (client) ID, Client secret (secret field, "stored encrypted, never shown again"), Cloud (Commercial / US Government / China), "Secret expires on" date, and a one-line hint with the two host names to allow.
  - Both: From ("the mailbox that sends" for Graph, with a hint to use a shared mailbox), Recipients (To), Cc, Bcc (hint: "Bcc is not shown to recipients"), Reply-to, Subject prefix, Layout (Wide / Compact, new channels preselect Wide), Subject style (Status first / Keep alarm and resolution in one thread), "Mark critical alarms as high importance".
- The validation in `channelForm.ts` mirrors 7.3.
- The **test result** moves from a toast (`ChannelsPanel.tsx:97-98`) to a small result panel in the channel row: OK or failed, the steps with times, the server's reply, the warnings, a copy button. Common failures show a plain-language cause and a fix line (table 8.4) above the raw text.
- A banner on a channel whose `secretExpiresAt` is within 30 days or past.
- Existing channels open in the form unchanged: transport SMTP, layout Compact.

---

## 8. Reliability and security

### 8.1 Retry classification

| Transport | Condition | Class | Note |
|---|---|---|---|
| any | network error, timeout, TLS handshake failure, context cancelled | retry | as today |
| SMTP | 4xx (`421`, `450`, `451`, `452`) | retry | Exchange throttling and greylisting |
| SMTP | 5xx on connect/auth/`MAIL`/`DATA` | permanent | as today (`ch_email.go:117-119`) |
| SMTP | 5xx on one `RCPT`, others accepted | success with warning | G3 |
| SMTP | 5xx on **every** `RCPT` | permanent | |
| SMTP | server size limit smaller than the message | permanent | |
| Graph token | 5xx, 429, network | retry | honour `Retry-After` |
| Graph token | 400/401 `invalid_client` (wrong or expired secret), `unauthorized_client`, tenant or app not found | permanent | text in 8.4 |
| Graph send | 202 | success | |
| Graph send | 401 | drop token, retry once inside the attempt; still 401 then permanent | wrong audience or tenant |
| Graph send | 400, 403, 404, 413 | permanent | bad MIME or recipient, access denied (consent or policy), mailbox not found, too large |
| Graph send | 408, 429, 500, 502, 503, 504 | retry | `Retry-After` honoured |

**`Retry-After` (engine change, small).** Add `RetryAfter time.Duration` to `SendInfo`. In `deliverOne` (`engine.go:546-551`) the next attempt is `now + max(Backoff(attempts), RetryAfter)` capped at 15 minutes; it counts as an attempt. Additionally a process-wide cooldown per `(tenant, mailbox)` makes other deliveries of the channel that are claimed in the next seconds return "throttled, retry in N s" without calling Graph, so a burst of 32 claimed deliveries does not produce 32 more 429s.

Timeouts: the existing 20 s sender timeout inside the 30 s dispatcher timeout (`channel.go:298`, `dispatch.go:66-71`); Graph uses one deadline for token plus send. Response bodies are read with a 64 KB limit.

### 8.2 Token endpoint down

Graph sends fail as retryable ("could not get a token: ..."); existing back-off applies (30 s doubling to 15 min, one hour of life, `retry.go:12-28`). After an hour the delivery is `dead` like any other. A cached, still-valid token keeps working through a token-endpoint outage, which is why the cache refreshes only near expiry. Outage of Graph itself is the same.

### 8.3 Header injection, recipients and size

All headers go through one helper that rejects control characters (the existing `oneLine` and `subjectLine` already do so for the subject, `ch_email.go:123-140`); addresses are rendered by `mail.Address.String()`; display names are RFC 2047 encoded by it; `Reply-To`, `X-VDCM-*`, `References` use enums and validated UUIDs. A test feeds CR/LF/NUL/U+2028 in every user-controlled field (name, prefix, channel name, detail, From display name, replyTo) and asserts the parsed message has the headers it should and no more. Recipient limit 50 in total (7.3). Size: our mail is bounded (at most 100 alarms in a payload, 25 listed, HTML ≤ 70 KB, text ≤ 25 KB, tested); a defensive cap of 1 MB makes anything larger a permanent error. Exchange Online allows far more.

### 8.4 Secret redaction and error text

`emailSender.classify` (`ch_email.go:107-121`) grows into `scrubErr(err, secrets ...string)`: it removes the password, the client secret and the **live access token** (which `Dispatcher` cannot know because it is created at send time) before the text leaves the sender; `Dispatcher.Send` then scrubs the stored secrets again as it does today (`dispatch.go:74`). `ChannelSecrets.values()` includes `ClientSecret`. HTTP error bodies are cut to 4 KB, collapsed to one line, and secrets removed; Graph `request-id` and `client-request-id` are kept (they are what Microsoft support asks for and are not secret). SMTP replies are shown as the server sent them with a hint appended, never replaced. Tests assert that no error, log line or delivery-log entry contains the password, the client secret or a token, with the fake servers deliberately echoing them back.

Common failures and the texts the web shows (the raw reply follows the hint; mappings are medium confidence, outside knowledge):

| Failure | What the server says | Text for the operator |
|---|---|---|
| Wrong tenant | token 400, `AADSTS90002` (tenant not found) | "Microsoft does not know this tenant ID. Copy the Directory (tenant) ID from the app's Overview page in the Entra admin center." |
| Wrong client ID or app in another tenant | `AADSTS700016` | "No application with this client ID exists in this tenant." |
| Wrong or expired secret | `AADSTS7000215` (invalid secret), `AADSTS7000222` (expired) | "The client secret is wrong or has expired. Create a new one and paste its Value (not the Secret ID)." |
| Admin consent missing | token succeeds, Graph 403 `Authorization_RequestDenied` / `ErrorAccessDenied`, or an access token with no `roles` | "The app has no Mail.Send application permission with admin consent. A tenant administrator must press Grant admin consent." |
| Restricted by policy | Graph 403 `ErrorAccessDenied` after consent | "An Exchange access policy does not allow this app to send as this mailbox. Check the policy and wait up to an hour after a change." |
| Mailbox not found | Graph 404 `ErrorInvalidUser`, `MailboxNotEnabledForRESTAPI` | "This sender mailbox does not exist in Exchange Online, is not licensed, or lives on-premises." |
| Throttled | 429 | "Microsoft is throttling this mailbox. Retrying after N seconds." |
| 535 auth failure | `535 5.7.3 Authentication unsuccessful`, `535 5.7.8` | "The server rejected the user name or password, or sign-in with a password is disabled for this account or tenant." |
| Basic auth disabled by tenant | `535 5.7.139` (security defaults), `5.7.57` client not authenticated | "SMTP sign-in with a password is switched off for this tenant or mailbox. Use the Microsoft 365 (Graph) transport." |
| Not allowed to send as the From | `550 5.7.60` | "The signed-in account may not send as this From address." |
| Open relay refused | `550 5.7.1 Unable to relay` | "The server does not relay for this sender. Use authentication, or add this host to a relay connector." |
| Recipient unknown | `550 5.1.10` / `5.1.1` | "The server rejected a recipient. The others were delivered." (warning) |
| Sender-restricted group | `5.7.133`, `5.7.134` | "The recipient group accepts mail only from authenticated senders." |
| TLS trust | `x509: certificate signed by unknown authority` | "The server's certificate is not trusted. Paste your CA certificate in Trusted CA certificate, or fix the server name." |
| TLS name | `x509: certificate is valid for ..., not ...` | "The certificate does not match the server name you entered." |
| Guard | `host ... is not in the allowed host list` | the allow-list message of 7.3 |
| Clock | Graph 401 `InvalidAuthenticationToken` with a time hint | "The monitor's clock may be wrong. Check NTP." |

### 8.5 Guard, proxy, sovereign clouds, redirects

Graph uses `Factory.client()` (`channel.go:301-306`): guarded dialing, no proxy, no redirects, 10 s TLS handshake (`guard.go:171-184`). Public Microsoft addresses pass `CheckIP`. A restrictive `VDCM_MON_NOTIFY_ALLOW_HOSTS` blocks them until added; we do **not** auto-allow them, so the operator's allow-list remains the single statement of what the monitor may reach (OPERATIONS.md:308). `cloud` selects among three fixed host pairs; there is no free-form endpoint, because a client secret is posted to the authority. For tests a `Factory.GraphBase`/`AuthorityBase` override exists, like `TelegramBase` (`channel.go:289`), and is never reachable from the API. No proxy support is added; if F-2 is "no direct access", the answer is an internal SMTP relay (D4) and a separate design for proxy support.

### 8.6 Rate limits and storms

The per-channel limiter (30 per minute default, `channel.go:171`, `retry.go:43-70`) delays, never drops. Exchange Online's daily recipient limit (about 10,000, medium) is not enforced by us: a flapping storm to 50 recipients could reach it. Mitigations: grouping (a rule with `groupWaitSeconds` collapses many alarms into one mail), the flapping state in the engine, fewer recipient addresses (use a distribution list or the NOC mailbox), and the new **channel health** line in the UI (last success, consecutive failures). A hard daily cap per channel is **not** built; add if the lab shows storms.

### 8.7 Clock

Graph client-secret authentication does not depend on the monitor's clock (relative lifetimes). The `Date` header and the relative ages use it (`ch_email.go:165`, `render.go:392`); an NTP note goes into OPERATIONS. Certificate-based credentials, which are clock-sensitive (about ±5 minutes), are a later option and not part of this design.

### 8.8 Audit

Existing: create, update, delete, test are audited without secrets (`http.go:317,347,364,411`). Added: `secretsChanged` names (7.4), `transport` in the test entry, and a `notification_channel.secret_expiry_warning` is **not** an audit event (it is a UI banner only).

---

## 9. Operator runbook

### 9.1 Exchange Online / Microsoft 365 with Graph (recommended for the cloud)

Names are as of late 2026 (outside knowledge, confidence medium); portal labels move, follow Microsoft Learn if they differ.

1. **Pick or create the sender mailbox.** A **shared mailbox** (no licence, hidden from the address list if you like), e.g. `service-health@yourdomain`. A user mailbox with an Exchange Online licence also works. It must be an Exchange Online mailbox, not on-prem (hybrid mailboxes on-prem do not work with Graph).
2. **Register the application** (Microsoft Entra admin center, App registrations, New registration). Name: "Service Health Monitor mail". Supported account types: **single tenant**. No redirect URI. Copy the **Application (client) ID** and **Directory (tenant) ID** from Overview.
3. **Create a client secret** (Certificates and secrets, New client secret). Choose an expiry (maximum 24 months; write the date in your calendar). Copy the **Value** immediately, it is shown once (not the Secret ID).
4. **Grant the permission** (API permissions, Add a permission, Microsoft Graph, **Application permissions**, `Mail.Send`; then **Grant admin consent for <tenant>** and check the green tick). This needs a tenant administrator (Global Administrator or Privileged Role Administrator, medium). Do not add delegated permissions or any other permission.
5. **Restrict the app to the one mailbox (do not skip).** Without this, `Mail.Send` as an application permission allows sending as **any** mailbox in the tenant. Either (a) classic ApplicationAccessPolicy, in Exchange Online PowerShell:
   `New-DistributionGroup -Name "ServiceHealthSenders" -Type Security -Members service-health@yourdomain` (a mail-enabled security group containing only that mailbox),
   `New-ApplicationAccessPolicy -AppId <client-id> -PolicyScopeGroupId ServiceHealthSenders@yourdomain -AccessRight RestrictAccess -Description "Service Health Monitor"`,
   `Test-ApplicationAccessPolicy -Identity service-health@yourdomain -AppId <client-id>` (expect `Granted`) and `Test-ApplicationAccessPolicy -Identity someone.else@yourdomain -AppId <client-id>` (expect `Denied`); or (b) the newer "Role Based Access Control for Applications in Exchange Online" (a service principal for the app, a management scope limited to the sender, a role assignment of the application Mail.Send role to that scope). Which of the two applies in your tenant, and how long it takes to take effect (up to about an hour), is for your Exchange administrator (medium).
6. **In the monitor** (Notifications, Channels, new email channel): Transport "Microsoft 365 / Exchange Online (Graph)", tenant ID, client ID, client secret, cloud, From = the sender mailbox, recipients. If `VDCM_MON_NOTIFY_ALLOW_HOSTS` is set, add `login.microsoftonline.com` and `graph.microsoft.com` first. Set `VDCM_MON_PUBLIC_BASE_URL`.
7. **Press Test.** The result panel lists the token and send steps and the Graph request id; check the message in a recipient's mailbox and open its source for T1.
8. **Mail flow for the domain** (the mail administrator's job): SPF includes `spf.protection.outlook.com`, DKIM enabled for the domain (Defender portal, Email authentication), a DMARC record. For external recipients also watch the tenant's outbound spam policy and sending limits (about 30 per minute and 10,000 recipients per day per mailbox, medium).
9. **Calendar the secret's expiry.** The monitor shows a warning from 30 days before the date you typed into "Secret expires on". Rotate by creating a second secret, pasting it into the channel, testing, then deleting the old one.

Optional hardening: Conditional Access for workload identities (needs the corresponding Entra licence) restricting the app to the monitor's public address; a certificate instead of a secret (a later work package).

### 9.2 Exchange Online over SMTP with OAuth (only if Graph is not allowed; release 3)

Register the app as above, add the application permission **Office 365 Exchange Online, SMTP.SendAsApp** and grant consent; in Exchange Online PowerShell register the app's service principal (`New-ServicePrincipal -AppId <client-id> -ObjectId <enterprise-app-object-id>`), give it FullAccess on the sender mailbox (`Add-MailboxPermission -Identity <mailbox> -User <service-principal-id> -AccessRights FullAccess`) and make sure SMTP client submission is enabled for that mailbox (`Set-CASMailbox -Identity <mailbox> -SmtpClientAuthenticationDisabled $false`). Monitor: SMTP, `smtp.office365.com`, 587, STARTTLS, authentication XOAUTH2. Medium confidence on every cmdlet; the Exchange administrator checks Microsoft Learn.

### 9.3 Exchange on-premises

Choose one.

- **Authenticated (recommended where the monitor must not be trusted by address):** use the Client Frontend connector (port 587). Server certificate must be trusted by the monitor: paste your CA (and the Exchange certificate chain's root) in "Trusted CA certificate". Create a mailbox for the monitor (`service-health@…`), type its name and password in the channel, From = that mailbox (or grant Send As). Authentication Auto.
- **Anonymous relay:** create a Receive connector (Frontend Transport, for example "Service Health relay", port 25 or a free port), set `RemoteIPRanges` to the monitor's address only, `PermissionGroups AnonymousUsers`, TLS offered; for external recipients grant `Ms-Exch-SMTP-Accept-Any-Recipient` to `NT AUTHORITY\ANONYMOUS LOGON` on it; make sure the From domain is an accepted domain. Channel: no user name, no password, STARTTLS if offered. A recipient group that requires authenticated senders will refuse (5.7.133).
- Check afterwards in the Exchange admin tools that the message tracking log shows the monitor's message (the "Queued mail for delivery" reply in the test result carries an internal id). Exchange has no outbound SPF check for internal recipients; external ones need SPF for the relay.

### 9.4 Gmail / Google Workspace

SMTP `smtp.gmail.com`, 587, STARTTLS, user = full address, password = an app password (2-Step Verification required; an administrator may disable app passwords). From must be the account or a verified alias. Workspace alternative: SMTP relay service with IP authorisation. Not recommended for a NOC that needs predictable delivery; fine for small sites.

### 9.5 The sending domain (everyone)

SPF, DKIM, DMARC are configured by whoever owns the domain; the monitor signs nothing. A mail that fails them is accepted by our relay and judged by the recipient. If recipients are internal only, they still want the From domain to be one the tenant or Exchange organisation owns. Ask the mail administrator to whitelist or tag the sender so critical alarms never go to Junk; the `X-VDCM-Severity` header can be used for such a rule.

---

## 10. Test plan

### 10.1 Offline (CI, no network, no credentials)

| Area | How | Asserts |
|---|---|---|
| SMTP AUTH variants | extend the fake server in `email_test.go:24-47`: advertise `PLAIN`, `LOGIN`, `PLAIN LOGIN`, `XOAUTH2`, none; reject at each stage with 4xx or 5xx; reject one `RCPT`; advertise `SIZE`; record the `EHLO` name | `auto` picks PLAIN then LOGIN; `login` works against a LOGIN-only server; no auth over `none`; partial acceptance sends to the good recipients and warns; all rejected is permanent; size limit is permanent; EHLO name is `heloName`; XOAUTH2 string correct and failure status decoded |
| TLS trust | self-signed server (`selfSigned`, `email_test.go:50`) with `tlsCaPem` set to its certificate | handshake succeeds with CA PEM and without `tlsSkipVerify`; fails without either; name mismatch error text |
| Graph and token | `httptest.NewTLSServer` for both endpoints through `Factory.HTTP` and `AuthorityBase`/`GraphBase` | token request is `client_credentials` with the right scope; bearer header; `Content-Type: text/plain`; the decoded body equals the MIME the SMTP path builds; 202 succeeds; token cached across sends and refreshed when `expires_in` is short; 401 refreshes once then permanent; 400/403/404 permanent; 429 and 503 retry with `Retry-After` in `SendInfo`; token 400 `invalid_client` permanent with the AADSTS text; token endpoint 500 retryable; slow server hits the timeout; concurrent sends make one token request (singleflight); a changed secret misses the cache |
| Secrets | fake servers echo the password, the secret and the token in their error bodies | none of them appears in any returned error, log record or delivery-log text (extends the existing `scrub` tests) |
| Guard | Guard with `AllowHosts` set and unset, loopback off | Graph channel fails with the allow-list message when the Microsoft names are not allowed; passes when added; fixed hosts per `cloud` (pinned test) |
| Validation | table tests of every rule in 7.3 | both transports, unknown fields per transport, 50-recipient limit, path characters in the Graph From |
| Compatibility | stored email config from before this change (JSON without any new field) | builds the same SMTP sender, same MIME headers except the documented `Message-ID` domain and added `X-VDCM-*`; **a golden of the complete MIME** for each event proves that nothing else changed |
| Header injection | every user-controlled field with CR, LF, NUL, U+2028 | parsed headers are exactly the expected set |
| Wide HTML goldens | `testdata/wide-{opened,opened-backup,resolved,repeat,flapping,test,grouped-same,grouped-mixed,digest25,grouped-resolved,nolink}.html` and `.txt` through `golden()` (as `email_golden_test.go`) | byte-stable output |
| Wide HTML properties | reuse `emailMessages` and `tagsBalance` (`email_html_test.go`) for both layouts; add 300-alarm and odd-data cases | balanced tags; no `<img`, `<script`, `url(`, `@import`; the only web addresses are the message's links; one `<h2`; button iff link; HTML ≤ 70 KB and text ≤ 25 KB; values escaped; table columns add up to the container width |
| **Outlook lint** | regex/parse test over every wide HTML | no `display:flex`, `display:grid`, `position:`, `float:`, `calc(`, `var(`, `rgba(`, `background-image`, `@font-face`, `<svg`, `<video`; every `<table` has `role="presentation"`, `cellpadding`, `cellspacing`, `border`; every cell with a `background:` also has `bgcolor`; `max-width` appears only on elements that also carry a `width` attribute; padding only on `td`; fonts at least 13 px; contrast ratio of every band and pill (computed from the colour constants) at least 4.5 to 1 |
| Plain text | property test over all variants | no HTML, no blank-only runs, lines ≤ 78 except URLs, every fact of the HTML is present in the text (where, services, since, age, detail, link, rule, sent time) |
| No stream ID | extend the reflection guard (`render_model_test.go:321-330`) and add a test with fixtures whose entity or subject text carries a stream-ID-like string in a field that **must not** reach the mail (none does, because `AlarmFacts` has no such field) | the strings never appear in HTML, text, subject or headers of any variant, SMTP or Graph |
| Headers | parse of the built MIME | `Message-ID` stable across retries and on the From domain; `References` root on single alarms only; `Importance` only for critical open/repeat/flapping; no Bcc header on the SMTP path and a Bcc header on the Graph path; test mail lists no addresses |
| Engine | `engine_test.go` style | `RetryAfter` moves `NextAttemptAt` to at least the given time, capped at 15 min; unchanged behaviour without it; the cooldown stops a burst |
| Web | `forms.test.ts` style | the form shows the right fields per transport; validation messages; an existing channel opens unchanged; the secret field never shows a value; the test panel renders steps and warnings |

Existing tests that need a deliberate update: the Message-ID assertion in `TestEmailPlainDelivery` (`email_test.go`, around line 268) and the goldens if `X-VDCM-*` headers appear in a MIME golden. Everything else in `internal/notify` must pass unchanged, in particular the Title, text and webhook goldens.

### 10.2 What needs the owner (and nothing is typed by an agent)

An agent never types, stores or reads a credential: the owner enters the tenant ID, client ID and client secret (or the SMTP password) in the web form themselves; the monitor stores them encrypted. An agent may press **Test** only on a channel the owner created and asks to test, and reads the non-secret result.

**Exchange Online (release 2), the owner or their Exchange/Entra administrator does:**
1. The runbook 9.1 steps 1 to 5. Hand back (not secret): tenant ID, client ID, sender address, output of the two `Test-ApplicationAccessPolicy` calls.
2. In the web UI create the channel, press Test, copy the result panel text (it contains the Graph request id) back.
3. **T1: header survival.** In the recipient's mailbox open the message source (Outlook: File, Properties, Internet headers; Gmail: Show original) and send back the header block only: `Message-ID`, `References`, `In-Reply-To`, `Auto-Submitted`, `Importance`, `X-VDCM-*`, `Content-Type` structure, and whether the Sent Items of the shared mailbox has a copy. Remove nothing but the recipient addresses if sensitive.
4. T2: send a test with a Bcc recipient and say whether that recipient got it and whether others can see it.

**Exchange on-prem, the owner or Exchange administrator does:** the connector setup (9.3); hands back the connector's `Get-ReceiveConnector | fl Name,Bindings,RemoteIPRanges,PermissionGroups,AuthMechanism,RequireTLS` (no secrets), the Exchange server certificate's issuer, and the test result.

**No tenant at hand:** a Microsoft 365 developer tenant is an option if the owner can get one (availability has varied; not assumed). Otherwise the lab validates SMTP (a Postfix or Mailpit container) and Graph stays validated only by the fake endpoints until a tenant is available; this must be said in the release notes.

### 10.3 Manual verification checklist (real clients)

Send the test mail and the sample goldens (opened, resolved, repeat, flapping, grouped-mixed, digest, backup, test) to a mailbox read in each client; keep screenshots.

| # | Check | Outlook desktop (Windows, classic) | Outlook web / new Outlook | Gmail web (and the app) | Apple Mail (macOS, iOS) |
|---|---|---|---|---|---|
| T3 | Open then resolve of one alarm form one conversation (with `subjectStyle: thread`) and, with `status`, say what happened | | | | |
| 1 | Container width, columns align, no horizontal scroll | | | | |
| 2 | Band colour, text readable, severity pill word visible | | | | |
| 3 | Summary strip two columns, stacks on a narrow window | | | | |
| 4 | Alarm table (10 and 25 rows), sub-headers, "+ N more" | | | | |
| 5 | Button (bulletproof), link opens the alarm, no VML artefacts | | | | |
| 6 | Dark mode: text readable, band still readable | | | | |
| 7 | Plain-text view complete (Outlook: Message options; Gmail: "Show original"; Apple Mail: Plain Text Alternative) | | | | |
| 8 | Preheader (list snippet) reads well, no `&zwnj;` garbage | | | | |
| 9 | Not clipped (Gmail "View entire message" not shown for 25 alarms) | | | | |
| 10 | Importance flag on a critical alarm; not on a minor one | | | | |
| 11 | Not in Junk; reply goes to Reply-To | | | | |
| 12 | Times: UTC (and local with `timeZone`), age text | | | | |
| 13 | Link scanner: open the message with Safe Links on, nothing changed in the monitor (links are read-only) | | | | |

Add the same table to the release notes with the results.

---

## 11. Work breakdown and releases

### 11.1 Work packages

| WP | Content | Files | Depends on | Parallel with |
|---|---|---|---|---|
| **WP0** | Config and secrets scaffolding: new `ChannelConfig` fields, `ClientSecret`, `SecretsSet`/`Merge`/`values`, validation for both transports, `secretsChanged` audit, `API_SPEC.md` rows, web types | `channel.go`, `http.go`, `API_SPEC.md`, `web/src/api/notifications.ts` | none | none (small, first) |
| **WP1** | Refactor: `buildMIME` out of `emailSender.compose`, `emailOpts`, `Message-ID` on the From domain, header helper, new `X-VDCM-*`, References root, Importance, Reply-To, Cc/Bcc; MIME goldens prove no other change | `ch_email.go` (split to `mime_email.go`), `email_test.go`, new goldens | WP0 | WP4 |
| **WP2** | SMTP hardening: `authMechanism` (LOGIN), `heloName`, `tlsCaPem`, `returnPath`, partial recipients, SIZE, `scrubErr` with hints, `SendInfo.Reply/Steps/Warnings`, fake-server variants | `ch_email.go` (`smtp_transport.go`), `email_test.go`, `http.go` (test detail) | WP1 | WP3, WP4 |
| **WP3** | Graph transport: token source and cache, `sendMail` MIME, error mapping, cooldown, `cloud`, test bases, Guard integration, fakes | new `graph_transport.go`, `oauth_token.go`, tests | WP1 | WP2, WP4 |
| **WP4** | Wide layout and text: `email_wide.go`, `email_text.go`, `BuildMessageN`, 25-row groups, variants, lint and property tests, goldens | new files, `render.go` (additive), `email_golden_test.go`, `testdata` | WP0 (opts struct) | WP1, WP2, WP3 |
| **WP5** | Web form: transport selector, new fields, test result panel, expiry banner, presets for group wait | `ChannelDialog.tsx`, `channelForm.ts`, `ChannelsPanel.tsx`, `RuleDialog.tsx`, tests | WP0 (types), WP2/WP3 for the `detail` shape | WP4 |
| **WP6** | Engine: `RetryAfter` and Graph cooldown | `engine.go:546-551`, `channel.go` (`SendInfo`), `engine_test.go` | WP3 | WP5 |
| **WP7** | Docs: API_SPEC, OPERATIONS (variables, runbooks 9.x, NTP note), ARCHITECTURE 5.11 paragraph, this file's status section | docs | all | after each WP |
| **WP8** (release 2) | `timeZone`, draft test endpoint, channel health line, `Reply` in delivery `Note`, `secretExpiresAt` banner | `render`/`email_wide.go`, `http.go`, web | WP4, WP5 | |
| **WP9** (release 3) | XOAUTH2 for Exchange Online SMTP | `smtp_transport.go`, `oauth_token.go` | WP2, WP3 | |
| **WP10** (release 4, optional) | IMAP poller for bounce and canary, per section 5 | new package | owner confirmation OD-7 | |

### 11.2 Releases

- **Release 1, the smallest valuable one: WP0 + WP1 + WP2 + WP4 + WP5 (SMTP part) + WP7.** The owner gets the wide mail with a complete plain-text part, threading headers, Cc/Bcc/Reply-To, LOGIN auth, an internal-CA field, partial-recipient delivery, and a test panel with the server's real answer. That alone serves **Exchange on-premises** and any SMTP server, and also Exchange Online tenants that still allow SMTP. No migration; existing channels unchanged (layout compact).
- **Release 2: WP3 + WP6 + Graph part of WP5 + WP8.** Exchange Online via Graph, `Retry-After`, time zone, test before save, expiry warnings. If OD-1 says "Exchange Online only", WP3 moves into release 1 in parallel with WP2 (they share only WP1).
- **Release 3: WP9** (only if requested).
- **Release 4: WP10** (only if the owner confirms a need after seeing 1 and 2).

Order inside release 1: WP0, then WP1; WP2 and WP4 in parallel; WP5 after WP0; WP7 continuously. Each WP ends with the full `internal/notify` and web test suites green and the goldens reviewed.

### 11.3 Risks

| Risk | Effect | Mitigation |
|---|---|---|
| Graph MIME mode drops or rewrites headers (Message-ID, References, Bcc) | threading and Bcc differ from the SMTP path | T1 test before release 2 ships; documented fallback (subject threading; JSON form without the text part) |
| Microsoft changes (Basic auth timetable, EWS, permission names, ApplicationAccessPolicy versus RBAC for Applications) | runbook goes stale | confidence tags in 4.7; runbook says "follow Microsoft Learn if labels differ"; nothing in code depends on retiring features |
| Secret expires silently | no mail, nobody told by mail | `secretExpiresAt` banner (OD-10), calendar step in the runbook, channel health line |
| Mail accepted but not delivered (SPF, DKIM, Junk, bounce) | NOC believes it was told | F-4, runbook 9.5, channel health, optional canary (release 4) |
| Over-broad `Mail.Send` | the app can send as anybody | runbook step 5; the document marks it as the one step not to skip; consider asking the owner to verify with `Test-ApplicationAccessPolicy` output |
| Outlook renders the table layout unexpectedly | ugly mail on the main client | lint test, table-only layout, T3 checklist, compact stays available |
| Dead deliveries after a credential fix | alarms lost in the first hour | OD-12; permanent only for real config errors |
| Alarm storm hits Exchange limits | throttling, 429 | grouping, flapping suppression, cooldown and `Retry-After`, limiter, DL recipients |
| Link opens a self-signed UI | reader hesitates | F-6 |
| No proxy support | Graph unreachable from a locked-down host | F-2 asks first; SMTP relay fallback |

### 11.4 Explicitly out of scope

EWS client; Gmail API and Gmail OAuth; DKIM signing in the monitor; images, CID attachments, charts, a service-health summary; an inbound mailbox poller in releases 1 to 3; acknowledge by reply or by one-click mail link; Sent-folder APPEND; a mixed open/resolved digest and engine changes for digests; per-user time zones and per-recipient rendering; HTML templates editable by operators; free-form OAuth authority URLs; HTTP proxy support; certificate-based Entra credentials; a daily send cap; a "retry dead deliveries" button (OD-12); per-alarm runbook or remediation text; changes to `Title`, `Text()`, `Where()`, `MaxListed`, the webhook v1 or Alertmanager documents.

---

## 12. Appendix: documentation edits that ship with each WP

- `docs/API_SPEC.md`: email `config` row (`:939`), `secretsSet` (`:931`), test answer `detail`, `test-draft` endpoint, "Email transports and layout" paragraph, audit `secretsChanged`.
- `docs/OPERATIONS.md`: the runbook sections 9.1 to 9.5 (or a link to them), the allow-list names for Graph beside `VDCM_MON_NOTIFY_ALLOW_HOSTS` (`:308`), an NTP and public-URL note, the secret-expiry routine.
- `docs/ARCHITECTURE.md` 5.11 (`:318-322`): one paragraph on transports and the wide renderer; `docs/DESIGN_NOTIFICATIONS.md` "Email" section: a pointer to this document for the wide layout.
- `docs/OPEN_QUESTIONS.md` A-20: note that Graph needs direct outbound HTTPS to two Microsoft hosts and that no proxy support exists.

---

## 13. Status

### WP0 and WP1 (2026-11-18): done, not deployed

**WP0, config and secrets scaffolding.** `ChannelConfig` has the sixteen additive fields of 7.1 (`transport`, `authMechanism`, `heloName`, `tlsCaPem`, `returnPath`, `tenantId`, `clientId`, `cloud`, `cc`, `bcc`, `replyTo`, `layout`, `subjectStyle`, `importance`, `timeZone`, `secretExpiresAt`), all `omitempty`; `ChannelSecrets.ClientSecret` is in `SecretsSet`, `Merge`, `IsEmpty` and `values()` (so `scrub` removes it from every error). The email validation moved to `internal/notify/validate_email.go` and implements 7.3 for both transports (`xoauth2` is refused with "not supported yet"; the Guard error for Graph names both hosts of the cloud and `VDCM_MON_NOTIFY_ALLOW_HOSTS`). `SendInfo` has the additive `Reply`, `Steps []SendStep`, `Warnings`, `RetryAfter`. `http.go`: the test answer has the additive `detail {reply, steps, warnings}` (omitted when empty), `notification_channel.update` audit `after` has `secretsChanged` (names), `notification_channel.test` audit has `ok` and (email only) `transport`. `API_SPEC.md` and `web/src/api/notifications.ts` follow. Tests: `email_config_test.go` (about 85 validation table cases, secrets merge and scrub, old stored channel round trip, GET never returns a secret, audit names, test detail), `internal/auth/redact_test.go`, `web/src/api/notifications.types.test.ts`.

**WP1, MIME refactor.** `internal/notify/mime_email.go`: `buildMIME(m Message, o emailOpts) ([]byte, error)`, `emailOpts`, `cleanLine`, `mimeWriter.hdr` (the one header writer, refuses control characters and U+2028/2029), `threadSubject`, `importanceHigh`, `renderEmailText`/`renderEmailHTML` (the layout hook: one `case "wide"` each, commented out until WP4). `emailSender.Send` builds the message first (a message that cannot be built is permanent and opens no connection), then sends RCPT for to, cc and bcc, each address once. Headers added to a default-configured message, exactly the 6.6 table: `Message-ID` on the From domain (Factory hostname, then `localhost.localdomain`, as fallbacks), `References` and `In-Reply-To` (`<alarm.ID@domain>`, single real alarm only), `Importance: high` and `X-Priority: 1` (critical and open, repeat or flapping, `importance` not `normal`), `X-VDCM-Delivery`, `X-VDCM-Event`, `X-VDCM-Severity`, `X-VDCM-Alarm-Id` (only when the value is a UUID or a known enum). `Cc` and `Reply-To` only when configured. `subjectStyle: "thread"` gives the opening subject to every mail of one alarm, "Re: " on the later ones; groups and the test mail never thread. No `Precedence` and no `List-Id` (6.6). Proof of "no other change": 15 messages were recorded from the code **before** the refactor (`testdata/mime_baseline/*.eml`, read-only) and `TestMIMEUnchangedExceptTheListedHeaders` compares what goes over SMTP now with them after removing the listed headers (Message-ID may differ only in its domain); `testdata/mime/*.eml` pins the full current output.

**Deviations from the design, with reasons.**

1. `internal/auth/redact.go` was touched (outside the listed files). The audit redaction masks the value of any key containing "secret", which would have turned `secretsChanged: ["clientSecret"]` and `config.secretExpiresAt` into `[redacted]`. It now keeps exactly those two keys when the value has the harmless shape (letters only, resp. `YYYY-MM-DD`); everything else is masked as before. Tested.
2. `X-VDCM-Delivery` is written (design 6.6 and D13 list it; the work order did not) and `X-VDCM-Alarm-Id` is added (work order; not in 6.6). Both only with validated UUIDs.
3. A `Factory.New` for `transport: "graph"` returns a permanent "not available in this build yet" until WP3 replaces it; validation already accepts a Graph channel (WP0 scope). Nothing in the web UI offers it yet.
4. `layout: "wide"` is accepted by validation and falls back to the compact bodies until WP4 adds the renderer.
5. Duplicate addresses inside `to` are now sent once (RCPT and `To:` header); before, a duplicated entry produced two RCPT commands. Validation counts distinct addresses for the limit of 50 (an entry list of 51 with duplicates is valid). A stored channel cannot have had more than 50 entries.
6. `secretExpiresAt` is a plain `YYYY-MM-DD` string. It is refused on an SMTP channel without a password ("only applies to a channel with a password or client secret"), following the "applies to" column of 7.1.
7. The Message-ID of a message without any delivery id used to be `<@vdcm-monitor>`; it is now `<unknown@domain>` (never happens in production, the engine always sets a UUID). The envelope sender is still the From address: `returnPath` is configurable and validated but used by WP2.

**Hooks for the next packages.**

- WP2: `emailSender.opts() emailOpts`; `emailOpts.envelope() ([]string, error)` is the RCPT list; `emailSender.Send` currently stops at the first rejected RCPT (unchanged behaviour) and returns an empty `SendInfo`: fill `Reply`, `Steps`, `Warnings` there. `validCAPem`, `hostRE` and the `authMechanism` enum are already validated; `ChannelConfig.TLSCAPem/HeloName/ReturnPath/AuthMechanism` are stored but unused by the sender. `subjectLine(prefix, m)` is kept (now built on `cleanLine`).
- WP3: `buildMIME(m, o)` with `o.BccHeader = true` gives the Graph bytes; `GraphHosts(cloud) (login, graph string, ok bool)` gives the fixed hosts; `EffectiveTransport(cfg)`; replace the stub branch in `Factory.New` (`c.Transport == EmailTransportGraph`); `ChannelSecrets.ClientSecret`; `SendInfo.RetryAfter`; `validMailboxForPath`.
- WP4: add `case "wide"` in `renderEmailText` and `renderEmailHTML` (`mime_email.go`); `emailOpts.Layout`, `emailOpts.TimeZone` (`*time.Location`, nil is UTC, set from `timeZone` by `emailSender.opts()`); the MIME goldens need `-update` only for wide cases, and the compact ones must stay byte-identical.
- WP5: the TypeScript types are in `web/src/api/notifications.ts` (`TestDetail`, `SendStep`, `SecretsSet.clientSecret`, all config keys optional).

### WP2 (2026-11-18): SMTP hardening, done, not deployed

Files: `internal/notify/ch_email.go` (now only `emailSender`, `opts`, `Send`, `subjectLine`), new `smtp_transport.go`, tests `smtp_transport_test.go` and the configurable fake server `smtp_fake_test.go` (PLAIN/LOGIN/none, STARTTLS and implicit TLS with a private CA, SIZE, per-stage refusals, a server that echoes the password, a silent server).

- **Own SMTP client.** `net/smtp` is no longer used: `smtp_transport.go` speaks the protocol on `net/textproto`, because `net/smtp` discards the text of a success reply (needed for `SendInfo.Reply`), cannot accept recipients one by one and chooses PLAIN only. Replies are capped at 1 MiB per session, and the context closes the connection when it ends (retryable "smtp connect: context deadline exceeded").
- **4.1 / 8.1 as asked.** `authMechanism` auto (PLAIN, else LOGIN from the server's `AUTH` list, the legacy `AUTH=` spelling too; neither offered is a permanent error naming what the server offers), `plain`, `login` (tried even when not advertised); `xoauth2` stays refused by validation. Credentials only after TLS: security `none` with a user name is refused by the sender itself. `heloName` for EHLO (default the From domain, else `Factory.Hostname`, else `localhost.localdomain`; HELO fallback for a server that rejects EHLO), `tlsCaPem` added to the system pool (never replaces it; a PEM without a certificate is permanent), `returnPath` as MAIL FROM (the From header is unchanged).
- **Recipients.** 5xx on one RCPT with others accepted is success plus a warning naming the address, the server's reply and "The others were delivered"; 5xx on every RCPT is permanent ("all N recipients were rejected, the first: ..."); a 4xx on any RCPT aborts before DATA and is retryable (so no recipient gets a duplicate); a SIZE limit below the message is permanent ("the message is N bytes, the server accepts at most M") and nothing is offered.
- **`scrubErr(err, secrets...)`** replaces `classify`: removes every secret passed in, keeps permanence, appends " (hint: ...)" for the 8.4 codes (535, 5.7.3, 5.7.139, 5.7.57, 5.7.60, 5.7.1, 5.7.133/134, 5.1.x, 5.2.0, 552, 4xx throttling, STARTTLS first, untrusted certificate, certificate name) without replacing the server's text. The sender passes the password plus its base64 forms and the base64 AUTH PLAIN blob, so a server that echoes the AUTH line is scrubbed too. Applied to the error, every step note, the reply and the warnings.
- **`SendInfo`** now carries `Reply` (final scrubbed reply, e.g. `250 2.6.0 ... Queued mail for delivery`), `Steps` (`connect`, `starttls`, `auth` with the mechanism in `Note`, `mail`, one `rcpt` per recipient with its reply, `data`, or `size`; each with milliseconds), `Warnings`; also on a failed send, so the test panel shows where it stopped.

Deviations: (1) a rejected recipient among accepted ones is no longer an error, so `TestEmailRejections` in `email_test.go` was changed to a single, rejected recipient (the partial case is tested in `smtp_transport_test.go`). (2) The EHLO name changed from Go's `localhost` to the From domain (G1, intended). (3) With default config and a user name against a server that advertises no AUTH, the error is now permanent ("does not offer sign-in"), before a plain retryable "server doesn't support AUTH". (4) The name-mismatch certificate text is covered by a hint unit test only (no second loopback address on macOS for an integration test). (5) `MAIL FROM` carries no `SIZE=` parameter, only the pre-check against the advertised limit.

### WP3 and WP6 (2026-11-18): Graph transport and engine Retry-After, done, not deployed

**Delivered.** `internal/notify/oauth_token.go`: client-credentials token source for the cloud's login host (`https://<login>/<tenant>/oauth2/v2.0/token`, scope `https://<graph>/.default`), process-wide cache keyed `cloud|tenant|client|sha256(secret)`, life = `expires_in` minus 5 minutes (at least 60 s, never past the real expiry), hand-written single-flight (a follower retries itself if the fetching caller was cancelled), 64 KB response limit, redirects refused on a copy of whatever client is passed (a 307 would re-post the secret), errors per 8.1/8.4 (400/401 permanent with the AADSTS hints, 408/429/5xx/other retryable, `Retry-After` read as seconds or HTTP date, capped at 15 min), secret (also URL-encoded) and tokens scrubbed from every error, step note and reply. The 8.7 clock note is the file's header comment. `graph_transport.go`: `graphSender` (`POST https://<graph>/v1.0/users/<address>/sendMail`, `Content-Type: text/plain`, base64 of `buildMIME` with `BccHeader`, a random `client-request-id` per request, one deadline for token plus send, 401 drops the token and repeats once inside the attempt, 400/403/404/413 permanent, 408/429/5xx retryable, errors one line, Graph `request-id`/`client-request-id` placed before Graph's own text so they survive the dispatcher's 500-character cut, `SendInfo.Reply` "202 Accepted request-id ... client-request-id ...", `Steps` token (requested or cached) and send, `Warnings`) and the process-wide per-(tenant, mailbox) `cooldownTable`. `Factory.New` builds it through `f.client()` (Guard dialer, no proxy, no redirects); the Guard is consulted for both cloud hosts by the validation that `New` already runs (allow-list hint text unchanged) and again at connection time. `engine.go`: `retryWait(attempts, RetryAfter)` = `max(Backoff, RetryAfter)` capped at 15 minutes (`maxRetryWait`), still one attempt; a throttled delivery gets `RetryAfter` = the cooldown left.

**Deviations.** (1) No `Factory.Tokens`/`GraphBase`/`AuthorityBase` fields: the token cache and cooldown table are package-level (`sharedTokens`, `graphCooldowns`), and the test bases are unexported fields of `graphSender` (`loginBase`, `graphBase`, `tokens`, `cooldowns`, `now`), unreachable from configuration; `Factory.HTTP` still replaces the client. (2) Any 2xx from `sendMail` is success (the design lists 202 only). (3) Statuses the 8.1 table does not list (other 4xx, 3xx, a token endpoint 403/404) are retryable, not permanent: the one-hour `MaxAge` bounds the cost, while a wrong "permanent" would drop alarms. (4) A cooldown also starts when the token endpoint answers 429/5xx with `Retry-After`, because no send can work either. (5) `Warnings` carries one entry when `bcc` is set ("Bcc recipients are sent as a Bcc header; confirm ..."), until T2 settles it; remove it afterwards. (6) The one WP0 test that pinned the stub, `TestFactoryGraphIsNotBuiltYet` in `email_config_test.go`, became `TestFactoryBuildsTheGraphSender`. (7) A throttled send is a real attempt for the engine (as the design says), so a burst of N deliveries burns one attempt each; only the wait is shared.

**Unverified Graph assumptions that the owner's real-tenant test T1/T2 must settle** (also listed at the top of `graph_transport.go`): (a) `sendMail` accepts a base64 MIME body with `Content-Type: text/plain` and answers `202` with an empty body; (b) Exchange Online keeps `Message-ID`, `References`, `In-Reply-To` (and `Auto-Submitted`, `Importance`, `X-VDCM-*`); (c) a `Bcc:` header in the MIME delivers to the Bcc recipients and hides them from the others; (d) the message lands in Sent Items, since MIME mode has no `saveToSentItems` switch and none is sent (so `saveToSentItems: false` is not offered); (e) the error body is `{"error":{"code","message","innerError"}}` and carries `request-id` and `client-request-id` as headers; (f) the real status for a missing consent or access policy is 403, for a mailbox that is not an Exchange Online mailbox 404, for throttling 429 with `Retry-After`; (g) the exact national-cloud host names in 4.2. Tests use fake token and Graph endpoints only (`httptest`), so none of this has met a real tenant.

### WP5 (2026-11-18): web form, done, not deployed

Files (all under `web/src`): `features/notifications/EmailFields.tsx` (the email block of the channel form, new), `ChannelDialog.tsx` (uses it), `channelForm.ts` (new state, validation mirroring 7.3, payload), `ChannelStatus.tsx` (test result panel, expiry banner, new), `testReport.ts` (8.4 hints, tolerant reading of `detail`, copy text, new), `secretExpiry.ts` (30-day rule, new), `ChannelsPanel.tsx` (panel and banner under the channel row, Graph target and type label), `common.tsx` (`SecretField` moved here), `features/vdcms/fields.tsx` (`TextField` takes an optional `list`). Tests: `emailChannelForm.test.ts`, `EmailChannel.test.tsx`; `NotificationsPage.test.tsx` changed one test (the test result is a panel, no longer a toast); the fake API (`test/fakeNotifyApi.ts`) knows Graph, `clientSecret` and `testAnswers`.

Behaviour worth knowing:

1. An existing email channel opens as SMTP and Compact and is saved with the body it always had; new keys are sent only when set. `transport` is sent only for Graph (empty means SMTP). A new channel preselects Wide.
2. `PATCH` replaces the whole `config`, so every key the form does not show would be lost on save. `returnPath` has no place in 7.6 but is stored, so it sits under Advanced next to the HELO name.
3. Secrets cannot be removed once stored, and the server refuses `password` on Graph and `clientSecret` on SMTP. The form therefore refuses to move a channel that holds an SMTP password to Graph (and the reverse) and says to create a new channel. If that is not wanted, the server needs a way to clear a secret.
4. "Secret expires on" is also offered on SMTP when a user name and a (stored or typed) password exist, because 7.1 allows it there.
5. The test button still tests the saved channel; the form says "save the channel first to test it". `test-draft` is not called.
6. The result panel is shown for every channel type (steps, reply and warnings only when `detail` has them), several results can be open at once, and a panel stays until dismissed. The expiry banner shows for any channel with `secretExpiresAt` within 30 days (inclusive) or past, counted in UTC calendar days.
7. Not done: the group-wait presets in `RuleDialog.tsx` (listed under WP5 in 11.1, a label change of release 2).
8. `web/src/api/notifications.types.test.ts` had a TypeScript error (`steps?.[0].name`) that failed `npm run build`; fixed with `?.`.

### WP4 (2026-11-18): wide layout and plain text, done, not deployed

**Delivered.** `internal/notify/email_wide.go` (`Message.wideHTML(o)`: 760 px table-only card, `bgcolor` attributes plus inline `background`, band, summary strip with "what happened" and "next step", bulletproof 44 px button, preheader, facts for one alarm, alarm table for groups with the columns of 6.2 summing to 720 px, severity sub-headers above ten rows, "+ N more" with a link, dark mode through `prefers-color-scheme` plus `[data-ogsc]`/`[data-ogsb]`, a narrow-screen media query that stacks the strip and shows a one-line summary under the alarm name while hiding the minor columns), `email_text.go` (`Message.emailText(o)`: complete standalone text, 78 columns, a URL is never cut, ASCII separators, same sections), both wired in the two `case "wide"` lines of `mime_email.go`. All variants of 6.3: opened, backup (full detail), resolved ("Lasted 6 min", "Opened → Resolved"), repeat, flapping, grouped same name (Alarm column dropped), grouped mixed, digest (a "Collected 11:42 to 11:52 UTC" sentence, only when every alarm of the group is listed), resolved group, test (transport table with a recipient COUNT, no address), no link. No images, no http(s) address other than the alarm links. Subjects are not touched; the stable thread subject works through the existing `subjectStyle` (tested with the wide layout). `emailOpts.TimeZone` is applied only in the wide renderers: "12:53 CET · 11:53 UTC" in HTML, "12:53 CET / 11:53 UTC" in the text, the zone abbreviation of each end of a span (so "02:30 CEST to 02:10 CET" across the end of summer time), the date added per clock when it differs from the day of sending; UTC when nil.

**`render.go` (additive).** `Message.Extra []AlarmLine` (lines 11 to 25), `WideMaxListed = 25`, `BuildMessageN(deliveryID, p, baseURL, now, listMax)`. `BuildMessage` is unchanged for every other channel (`Alarms` still holds 10, `Total`, `Title`, `Text()`, webhook, Alertmanager identical); it additionally fills `Extra`, so the engine (not edited) hands the email channel 25 rows without any change. Hook: a caller that builds with `BuildMessageN(..., 25)` gets the same wide mail.

**Deviations, with reasons.**

1. `emailOpts` has no `ChannelName`, `Transport` or `RecipientCount` (it lives in `mime_email.go`, outside this WP's files). The footer therefore has "Rule" and "Ref" but no "Channel:"; the test mail's transport line is derived (`BccHeader` set means Microsoft Graph, else SMTP), the sender is the From address and the recipients are counted from `emailOpts.recipients()`. WP8/WP3 can add the fields and one line in `testTable`.
2. Fonts are 13 px minimum everywhere (design 6.2 says labels 12 px, 6.5 and 10.1 say 13 px; the stricter rule is enforced by the lint). The font stack is `emailFont` without `BlinkMacSystemFont` and `Helvetica` (`wideFont`): it is written on every cell because Outlook does not inherit it through tables, so a shorter list keeps the mail under budget.
3. Major is drawn in `#d13f12` in the wide layout (the compact `#d84315` has 4.44:1 against white, the lint requires 4.5:1). The compact layout is untouched.
4. A size guard: if the HTML exceeds 64 000 bytes (text 22 000) rows are dropped (a quarter at a time, never below 3) and counted in "+ N more", so hostile or huge values can never push the footer or the 70 KB / 25 KB budgets; 25 rows of ordinary data are about 54 KB.
5. Zebra colour is on the `<tr>` (bgcolor and background) not on each cell, to save about 4 KB. Whether Outlook desktop honours `bgcolor` on `<tr>` is not verified (T-series real-client check); the worst case is no zebra.
6. `mime_email_test.go` (WP1 test, not on the ownership list) asserted that layout `wide` equals compact "until WP4"; one line changed so only unknown layouts are compared with compact.
7. Bidirectional embedding and override characters (U+202A to U+202E, U+2066 to U+2069) and all control characters are removed from every value; the NUL, ESC, line separators and C1 controls become spaces.

**Tests.** `email_wide_golden_test.go` (goldens `testdata/wide-*.html|txt` for opened, opened-backup, resolved, repeat, flapping, test, test-nolink, grouped-same, grouped-mixed, digest25, nolink, grouped-resolved, n1, n2, n14, n300, opened-berlin, grouped-berlin; layout selection; `BuildMessageN`/`Extra` limits), `email_wide_props_test.go` (hostile data: markup, quotes, emoji with joiners, RTL, bidi override, control characters, 5000-character names, 1/2/14/300 alarms, UTC and Berlin: balanced tags, no raw angle brackets outside tags, forbidden tags and `url(`, only the alarm links, one `<h2`, button iff link, HTML ≤ 70 KB and text ≤ 25 KB; the Outlook lint: forbidden CSS list, `role`/`cellpadding`/`cellspacing`/`border` on every table, `bgcolor` wherever there is a `background:`, `max-width` only with a `width` attribute, padding only on `td`, 13 px minimum, no comments, columns sum to 720; contrast of every band, pill, button and dark-mode pair at least 4.5:1; text: 78 columns except URLs, no HTML, no blank runs; facts present in both parts; no-stream reflection guard on `Message`, `AlarmLine`, `AlarmFacts`, `wideView` and a scan of every variant; test mail lists no recipient address; MIME: subject and threading headers equal across layouts, parts are the wide renderers' output), `email_wide_tz_test.go` (UTC and Europe/Berlin in winter and summer, the end of summer time 2026-10-25, its start 2026-03-29, date shown per clock). Preview HTML and screenshots (headless Brave, dark scheme, 760 and 375 px) are in the session scratchpad `email-preview/`; the 375 px check found and fixed an overflowing button and a doubled indent.
