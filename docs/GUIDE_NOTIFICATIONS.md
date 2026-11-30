# Notifications: setup and recommendations (2026-11-18)

For the person who runs the monitor. Everything is under **Notifications** in the top menu, with four tabs: **Rules**, **Channels**, **Maintenance and silences** and **Delivery log**. Creating channels and rules needs the engineer role; operators can read everything and manage maintenance windows and silences. Reference: `API_SPEC.md` section 3.9; message layouts: `DESIGN_NOTIFICATIONS.md`; email transports and the Exchange runbook: `DESIGN_EMAIL_CHANNEL_2026-11-18.md` section 9.

## 1. The model in one minute

- A **channel** is where a message goes: email, Slack, Teams, Telegram or a webhook.
- A **rule** decides which alarms go to which channels: severity, category, device, service tag, alarm name, time of day, how long to collect alarms into one message, whether to remind, whether to announce the resolve.
- Rules are checked **in order**. Every rule that matches sends; a rule with **Stop at this rule** hides the rules below it for the alarms it matched.
- A **maintenance window** (planned, can repeat) and a **silence** (quick, for one alarm or name) stop messages for what they cover.
- Every attempt is in the **Delivery log**. A failed send is retried with growing pauses for up to one hour, then it is marked dead and not replayed.
- Alarms that clear inside their raise soak (a few seconds, see `API_SPEC.md` alarm states) are never announced.

## 2. Set it up (first time, 20 minutes)

1. **Public address first.** Set `VDCM_MON_PUBLIC_BASE_URL` (OPERATIONS.md section 7) to the address people type. Without it a message has no "Open alarm" button or link. Make sure the readers' PCs trust the monitor's certificate (OPERATIONS.md section 12.1), or the link opens a warning page.
2. **Allow-list, if you use one.** When `VDCM_MON_NOTIFY_ALLOW_HOSTS` is set, add your mail server. For Exchange Online with Graph add `login.microsoftonline.com` and `graph.microsoft.com`.
3. **Channels tab, add a channel** and press **Test** on it. The test sends the real sample message and shows the server's answer. Do this for every channel before any rule uses it. A channel must be saved before it can be tested.
   - **Email, SMTP server or on-premises Exchange:** server, port, encryption (`starttls` for port 587, `tls` for 465), user and password if the server wants them. For an internal CA paste the CA certificate instead of ticking "skip verification".
   - **Email, Gmail:** server `smtp.gmail.com`, port 587 with `starttls` (or 465 with `tls`), user = the full Gmail address, password = a Google **app
     password** (turn on 2-Step Verification, then Security > App passwords; the normal account password is refused with `535 5.7.8 BadCredentials`).
     Spaces in a pasted app password are ignored. Gmail sends as the signed-in address whatever From says. A Workspace admin may switch app passwords off.
   - **Email, Exchange Online:** choose the Microsoft 365 (Graph) transport; the one-time Entra app registration is in `DESIGN_EMAIL_CHANNEL_2026-11-18.md` section 9.1.
   - **Slack / Teams:** paste the incoming-webhook (Slack) or Workflows webhook (Teams) address. **Telegram:** bot token and chat id. **Webhook:** URL, format and an optional signing secret.
4. **Rules tab, add the rules of section 3** (two or three are enough to start). Use the rule's **Test** button; it sends a sample through each of its channels even while the rule is disabled.
5. **Watch the Delivery log for a day.** Failed and dead rows say what the server answered.

## 3. Recommended rules

Start with these three. Adjust names and tags to your site.

| Rule | Who it is for | Matches | Channels | Group for | Remind | Resolve |
|---|---|---|---|---|---|---|
| **1. Act now** | the person on duty | severity at least **major**, opens and starts flapping | a chat channel **and** email | **0 to 30 s** | every **30 to 60 min** while not acknowledged | on |
| **2. Digest** | the team, read when convenient | severity **minor and below** | email (wide layout) | **600 s** (10 min) | 0 | off |
| **3. Premium first** (optional) | the service owner | service tag `premium`, any severity at least minor | the owner's channel | 30 s | 0 | on |

Why these settings:

- **Keep "Act now" fast.** The group window starts with the first alarm, so every second of it delays the first message. 0 to 30 seconds still folds a burst (a switch reboot, a lost feed) into one message.
- **Digest the rest.** Minor alarms are for reading, not for waking anyone. A 10-minute window turns a stream of small alarms into one table, and no resolve mail keeps it short.
- **Two kinds of channel for "Act now".** A chat channel and an email fail for different reasons. A delivery that fails for an hour is dropped, so one working path matters more than a pretty message.
- **Reminders only for what needs a person.** A reminder repeats while the alarm is open **and not acknowledged**; acknowledging in the monitor stops it. Teach the team to acknowledge, and keep reminders off the digest rule.
- **Resolve messages on the urgent rule only.** The all-clear matters for what you were told about. It is only sent for alarms that rule announced.
- **Order.** Put the narrow rule (premium, a named customer) first. Use **Stop at this rule** only when the narrow rule should replace the broad one, otherwise the same alarm also reaches the broad rule's channels.
- **Match by service tag, not by device,** when you can: tags follow the service when a device is replaced. Tag a service on its own page (an engineer can edit the tags), then use the tag in the rule.
- **Do not match on alarm name unless you must.** Severity and category (P1, P2, P3 are the ETR 290 priorities) stay valid when alarm names change.

### What to send where

| Channel | Good for | Watch out for |
|---|---|---|
| Telegram, Slack, Teams | urgent, short, read on a phone; the message carries a button to the alarm | a muted chat is not an alert; keep the on-call channel quiet and small |
| Email, wide layout | digests, shift handover, audit trail, large groups (up to 25 alarms in a table) | slow to be read; use a **distribution list or shared mailbox** as the recipient, not 30 addresses |
| Webhook | tickets, paging tools, your own automation | verify the signature on the receiver; the same delivery id arrives again on a retry, so de-duplicate on it |

## 4. Email recommendations

- **Layout.** New channels default to **Wide** (760 px, a table of alarms, a full plain-text part). Keep **Compact** only for a channel read on phones.
- **Recipients.** One distribution list in **To**, people in **Cc** only when they must see it, **Bcc** for a small audience. At most 50 addresses per channel.
- **From.** A dedicated address such as `monitor@your-domain`; for Exchange Online a **shared mailbox** (usually no licence needed; check with your Microsoft 365 admin). Ask whoever runs your mail domain to set up SPF, DKIM and DMARC for it, otherwise mail may land in junk.
- **Subject.** Leave it on **Status first** (`MAJOR · SRT input link lost`, `RESOLVED · …`): the severity shows in the mail list. Choose **Keep alarm and resolution in one thread** only if your team prefers threads over scanning the list; the subject then no longer starts with the status.
- **Time zone.** Mail times are UTC with a relative age ("7 min ago"). Set a **Time zone** on the channel if your readers want local time.
- **High importance** is added to critical alarms by default; turn it off only if your mail client misuses it.
- **Exchange Online limits.** About 30 messages per minute and about 10,000 recipients per day per mailbox (Microsoft's figures, not enforced by the monitor). The channel's own limit of 30 per minute matches the first. Grouping and a distribution list keep you under the second.
- **Secret rotation.** A Graph client secret expires. Enter its end date in **Secret expires on**; the channel shows a warning 30 days before. Create the new secret first, paste it into the channel, then delete the old one.

## 5. Avoiding a notification storm

What already helps without any setting: an alarm must survive its raise soak before it is announced; a toggling alarm is one flapping message, not one per toggle; each channel sends at most 30 messages a minute (`rateLimitPerMinute`; extra messages wait, they are not dropped); when Exchange Online throttles, the monitor waits as long as Microsoft's `Retry-After` says.

What you should set:

1. **Never leave "Group alarms for" at 0 on a broad rule.** 0 means one message per alarm. Use 30 to 60 seconds for broad urgent rules and 600 for digests.
2. **Use maintenance windows for planned work** (add the tag of the site or the devices). Use a **silence** for one noisy alarm you are working on; it ends by itself (at most 90 days) and records who and why.
3. **Group at the right level.** One rule, one channel, one window gives one message. Three channels on one rule give three messages, which is what you asked for; do not add a second rule that matches the same alarms for the same channel.
4. **Watch for a root cause.** A device that goes away raises many consequential alarms. Rules with severity at least major and a short group window show the first message within seconds and the rest in the same table.
5. **Check the log after a bad day.** If the delivery log shows many failed, retried or dead rows, widen the group window or move the digest to a mailbox list.

A single email cannot hold both opened and resolved alarms: they are separate messages. That is deliberate (a resolve is only sent for an alarm that was announced).

## 6. Keep it healthy

- **Test after every change** to a channel or a rule, and **once a month** on a quiet day. A dead mail server is silent until the day it matters.
- **Read the Delivery log weekly.** Rows that failed, were retried or went dead are the early warning. A channel that fails all day is not an alert path.
- **Have two people in "Act now",** and a way to reach the team when the monitor itself is down (the monitor cannot notify about its own outage).
- **Review the rules every quarter:** remove a channel for people who left, check that the tags still name real services, make sure the digest is still read.
- **Know the limits:** messages are not replayed after an hour of failing; the monitor never writes to your devices; no message ever contains an SRT or RIST stream ID.
