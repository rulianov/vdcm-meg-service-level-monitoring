# Notification message design (2026-11-15)

Goal: nicer, friendlier, more informative messages on every channel; Telegram first, read on a small handheld phone.
Owner rules: do not break what works; tests; an SRT/RIST stream ID is never shown.

## Facts that shape the design
- The only message builder is `BuildMessage` (render.go), called by the engine and by `SampleMessage` (http.go). The delivery list in the web UI shows `Title` (http.go, `BuildMessage(...).Title`).
- `Title` is also the webhook `title` and the Alertmanager `summary`. Tests pin it. **Title stays byte-identical.** A new `Subject` is used for the email subject and the Slack/Teams fallback text.
- API_SPEC promises "at most 10 alarms" in a webhook: `MaxListed = 10` stays. The Telegram cap of 5 alarms is applied at render time only.
- There is no timezone setting for channels or the app: UTC plus relative time ("7 min ago"). A later optional `ChannelConfig.TimeZone` is out of scope.
- The web UI has no preview page; the channel test button sends `SampleMessage` through the real channel, so the new look shows up with no UI change.

## Principles
1. One presentation model computed once in `BuildMessage`; channels only lay out and escape.
2. Line one is the headline: icon, severity word, what. Place second (vdcm › entity). Lines aim at 36 characters or fewer (no wrapping on a phone).
3. Relative plus absolute time, always computed from `m.SentAt` (deterministic). Absolute time is short ("11:53 UTC", date only when not the day of SentAt).
4. Telegram shows at most 5 alarms; the rest is "➕ N more" plus a button. Same-name runs are collapsed into the header.
5. Contract safety: `Title`, `Text()` structure, `Where()`, `MaxListed`, webhook v1 and Alertmanager untouched except additive fields.
6. No stream IDs: every new string derives from existing `AlarmFacts` fields (Name, Subject, EntityName, EntityNet, VDCMName, Services). Never add such a field; a reflection test fails if `AlarmFacts` gains a field whose name contains "stream".

Wording: severities Critical / Major / Minor / Warning / Info; "Alarm opened"; "Resolved after 6 min"; "Still open for 1 h 20 min"; "Flapping"; "Test notification". Durations `<1 min`, `7 min`, `1 h 20 min`, `2 h`, `1 d 3 h`; under a minute "just now".

## Presentation model (render.go / model.go)
- model.go: `(f AlarmFacts) whereParts() (vdcm, entity, detail string)`; `Where()` is rebuilt from it and stays byte-identical. `entity` includes " (net :34004)"; `detail` is the Subject (redundancy with entity, or no entity).
- `Message` gains: `Subject`, `Icon`, `Headline` ("Major · SRT input link lost"), `EventWord`, `Counts []SevCount` (highest first, over all payload alarms).
- `AlarmLine` gains: `Icon`, `Place` (vdcm › entity), `Entity`, `Detail` (full), `DetailShort` (≤ ~140 chars), `Age`, `Duration` (time.Duration), `AgeText`, `DurationText`, `TimeText` ("11:53 UTC · 7 min ago" or "11:53–11:59 UTC · lasted 6 min"). `Where`, `Since`, `ClearedAt`, `Link` stay.
- Helpers: `severityIcon` (🔴 critical, 🟠 major, 🟡 minor/warning, ℹ️ info/unknown), `eventIcon` (✅ resolved, 🔁 repeat, 🌊 flapping, 🧪 test), `severityWord`, `fmtDur`, `fmtAgo`, `shortTS`, `subjectFor(m)`, `shortenDetail(s, 140)`: strip leading "Service X: ", strip "Backup lost: " / "Backup degraded: "; if it contains " (feed chain: …)" prefer that cause plus the programme; otherwise cut at a word boundary and append "…". Plain truncation is the fallback (best-effort parsing of internal strings).
- `title()`/`Title` unchanged. `Text()` keeps its structure (Title first line, `- Name (sev)`, `Where:`, `Services:`, "Open in …: url", `Rule:`) and gains the age in the Since line ("Since 2026-11-06 11:53 UTC (7 min ago)"), "Duration:" when cleared, "Detail:" for backup alarms (full text). It is the email text part and the Telegram fallback.
- Shared escapers `escHTML`, `escSlack`.
- ch_http.go is split mechanically into ch_slack.go, ch_teams.go, ch_telegram.go, ch_webhook.go; `HTML()` moves to email_html.go.

## Telegram
`telegramMessage(m) (text string, markup any)`; `sendMessage` gets `reply_markup` `{"inline_keyboard":[[{"text":"Open alarm","url":link}]]}` ("Open all alarms" for groups, "Open notifications" for the test). Safety nets: on 400 BUTTON_URL_INVALID resend without the button with an `<a href>` link in the text; on 400 "can't parse entities" resend as plain `m.Text()`; the 4000-character guard stays as the last resort. Names/entities in `<code>`, secondary text `<i>`. Only tags b, i, code, a. Optional (owner call, not now): `disable_notification` for resolved.

```
🟠 Major · SRT input link lost
📍 vdcm-lab-1 › Output TS 3
📺 News HD
🕐 11:53 UTC · 7 min ago
Rule: Critical to NOC
[ Open alarm ]
```
If Place is longer than 38 characters it splits into two lines (vdcm, entity).

Resolved:
```
✅ Resolved · SRT input link lost
📍 vdcm-lab-1 › Output TS 3
⏱ Resolved after 6 min (was Major)
🕐 11:53–11:59 UTC
[ Open alarm ]
```
Repeat: `🔁 Still open · name` / `🟠 Major · for 1 h 20 min` / place / `🕐 since 11:53 UTC`.
Flapping: `🌊 Flapping · name` / `🟡 Minor · up and down since 11:53` / place.
Group of 14, same name (name collapsed into the header):
```
🔴 14 × Output bitrate zero
Critical · opened 7 min ago
📍 Output TS 3 · vdcm-lab-1      (5 lines)
➕ 9 more
Rule: Critical to NOC
[ Open all alarms ]
```
Mixed names/severities: header `🔴 14 alarms · 🔴 3 · 🟠 5 · 🟡 6`, then 5 items of 2 lines (`🔴 name` / `    entity · vdcm`), `➕ 9 more`.
Backup lost: `🟡 Warning · Backup lost` / place / `📺 The Gold Plaza` / italic `DetailShort` (full text stays in email, web, webhook, Text()).
Test: `🧪 Test notification` / `Your Telegram channel works.` / place / `[ Open notifications ]`.

## Email
Subject (set `Message.Subject`; the channel's subjectPrefix is still prepended; no emoji; ≤ ~100 chars; severity word first so phone lists show it):
`MAJOR · SRT input link lost`, `RESOLVED · SRT input link lost (6 min)`, `STILL OPEN · MAJOR · …`, `FLAPPING · …`, `CRITICAL · 14 alarms opened`, `WARNING · Backup lost · SRT caller :55012`, `TEST · Service Health Monitor`. `Subject` goes through `oneLine` (header injection).

HTML: single column, table layout, inline styles, `bgcolor` attributes for Outlook, no images. Hidden preheader ("Major · vdcm-lab-1 › Output TS 3 · 7 min ago"). Card max 600px, white, dark text (stays legible under Gmail auto-inversion); coloured band in the severity colour (dark text on yellow, green for resolved) with event word + severity pill and the alarm name in an `<h2>` (email_test asserts an `<h2`); then label/value rows (Where, Services, Since with age, Detail italic full); divider between alarms (up to 10), "+ N more"; bulletproof 48px button (`<td bgcolor>` + `<a>` with padding); footer "Rule: … · sent 12:00 UTC" and the product name. `<meta name="color-scheme" content="light dark">` plus an optional prefers-color-scheme block. Outlook ignores border-radius and max-width: degrade gracefully.

## Slack
`text` fallback = `m.Subject`. Header block "🟠 Major · name". Section mrkdwn with bold name linked `<url|name>` (escaped) and `fields` for Where, Services, Since + age (2 columns). Backup detail in an italic context block (`DetailShort`). Groups: summary context line with counts then one compact section per alarm (≤ 10 blocks, far below the 50-block limit). Context line: rule and sent time. Button "Open alarm", `style: danger` for critical, `primary` otherwise. No button without a link.

## Teams (Adaptive Card 1.4)
Header `Container` with `style` attention / warning / good / accent holding a bold headline TextBlock with the icon; subtle small TextBlock "Rule · sent time"; per alarm a `FactSet` (Where, Services, Since + age); backup detail in an italic subtle TextBlock; groups use compact TextBlock lines instead of FactSets; `msteams.width: "Full"`; `Action.OpenUrl` with `style: positive`.

## Webhook / Alertmanager (additive only)
Top level: `headline`, `subject`. Per alarm: `entity`, `detail` (full), `ageSeconds`. Alertmanager: annotation `detail` only (no new labels: they would change grouping). Every legacy key and value unchanged (`where` stays the old `Where()`).

## Must not change
`Title`; webhook v1 keys/values; Alertmanager labels/fingerprint/status; `MaxListed`; dedupe/grouping/retry; `Where()` output; `DisplayName` and rule matching on `Name`.

## Test plan
Goldens to regenerate (`go test ./internal/notify -update`, review the diff): text opened/resolved/repeat/flapping/grouped/test, opened.html, opened/resolved slack, opened teams, opened webhook (additive), opened.telegram.html.
Goldens to add: Telegram HTML resolved/repeat/flapping/test/grouped14/grouped-mixed/backup-lost, opened.telegram.json (with reply_markup), subjects.txt, Slack grouped/backup, Teams resolved/grouped, email HTML resolved/grouped/backup.
Property tests over all events × {1, 2, 14, 300 alarms} × odd data (`<b>&"'`, emoji, 5000-char names): Telegram ≤ 4096 chars (≤ 4000 on the HTML path); tags balanced and only b/i/code/a; no raw `<` `>` `&` outside tags/entities; no empty bullets or blank-only lines; grouped ≤ ~22 lines and ≤ 5 listed alarms; `DetailShort` ≤ 141 chars; email HTML has no `<img` and no http other than the link; Slack/Teams header and action exactly when a link exists; webhook v1 has every legacy key; `Where()` unchanged; AlarmFacts reflection guard (no field name containing "stream").
Existing tests to update: email_test.go:265 (subject now `[vDCM] MAJOR · Sample alarm: SRT input link lost`), email_test.go:366 (set `m.Subject` as well as `m.Title`), channels_test.go:90 (Slack section → fields), channels_test.go:143 and :168 (Telegram: link in reply_markup; the 4000 guard exercised directly; add the two 400-retry tests), backup_text_test.go (add DetailShort and Telegram assertions), netendpoint_test.go. engine_test/http_test keep passing because Title is unchanged.
Docs: API_SPEC.md ~l.532 and ~l.944 (new additive webhook fields), ARCHITECTURE.md 5.11 short "message format" paragraph.

## Status
- Slack, Teams and webhook/Alertmanager (work package C) implemented 2026-11-15: `ch_slack.go`, `ch_teams.go`, `ch_webhook.go`, goldens `{opened,resolved,grouped,backup,test}.slack.json`, `{opened,resolved,grouped,backup}.teams.json`, `{opened,backup}.webhook.json`, `{opened,backup}.alertmanager.json`, property tests in `slack_props_test.go`, `teams_props_test.go`, `webhook_compat_test.go`. Choices made: the Slack button of a resolved or test message is `primary` even when the severity is critical; the Slack header and the Teams headline use `Icon` and `Headline`; Slack links are `*<url|name>*` with `|` in a name shown as `¦` and `&`, `<`, `>` escaped; a link URL has space, `<`, `>`, `|` percent-encoded.
