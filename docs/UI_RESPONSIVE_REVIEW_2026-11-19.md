# UI responsive review, 2026-11-19

Owner request: "render the web pages with different data and try to make them adapt to different screen resolutions better". Two earlier bugs set the pattern: the Health badge overlapped the channel name in the Services table, and the "Low confidence" identity chip was clipped and ran into the Devices column. Both were patched by widening column numbers; this review looks for the cause and for the same defect elsewhere.

Scope: web UI only (`web/`). Nothing was deployed; the lab, the lab vDCMs, the k3s cluster and ECR were not touched. All data is synthetic and in memory; no stream ID, address of a real device or credential is in any fixture.

## Root cause

`DataTable` turned every column's `size` into an `fr` weight with a minimum of 0 (`minmax(0, <size>fr)`). A `size` is therefore a share of the free width, not a width. At a table width below roughly the sum of the sizes (1700 px for the channel list) every column was squeezed in proportion, so the Health badge (needs 108 px) got 60 px and ran into the name, chips were cut mid-word, and the rows never scrolled because each row was `w-full`. Widening one number moved the problem to the next narrower window.

## Fix in `components/ui/DataTable.tsx`

- Every column has a minimum (`minSize`, in px at the default type size, emitted as `rem` so the wall density scales it). The grid template is `minmax(<min>rem, <size>fr)`: the size still says how the free width is shared, the minimum says what the content needs. A column without `minSize` keeps 60 % of its size, at least 56 px.
- Header and rows are at least as wide as the minimums add up to, so a table that cannot fit scrolls sideways inside its card instead of overlapping cells. The page never scrolls sideways.
- New prop `hideOrder`: the ids of the columns to drop, first one first, until the remaining minimums fit the measured width (ResizeObserver; with no layout, as in a test, nothing is dropped). A column that is not listed is never dropped. Pure helpers `minWidthOf` and `columnsToHide` are exported and unit tested.
- Clipped text gets a tooltip: on hover a cell or header whose text is clipped (the cell itself or a `.truncate` child) gets `title` with its full text; the title is removed again if the text fits after a resize; a cell whose content has a `title` of its own is left alone.

Tables configured (minimums measured from the real chips, `hideOrder` = what goes first):

| Table | Dropped first, in order | Never dropped |
|---|---|---|
| Services (channel list, `ChannelTable`) | Device tags, Functions, Devices, Where, Since | Health, Channel, Protection, Identity, Alarms, Worst issue |
| Services of a device (`ServiceTable`, list) | Functions, Devices, Where, Since | the same |
| Overview (`UnhealthyGroups`) | Where, Since | Health, Service (with its protection marks), Worst issue, Alarms |
| Devices | Tags, Version, Last discovery, HA, Management address | Health, Name, Type, REST / Svc / Host reachability |
| Alarms (also per service and per device) | Cleared, PID, Services, Duration | Severity, Alarm, Where, State, Raised |
| Incidents | Ack, Duration, Services | the rest |
| Alarm audit by device | Privileged credential, Checked | the rest |
| Alarm policy | Source, Flaps when, Category, Raise / clear | the rest |

## Matrix checked

Method: `web/.responsive-harness/` mounts the real app (router, pages, queries) on the in-memory fake backend of `src/test` with synthetic fixtures (`data.ts`), inside iframes of an exact CSS width, and runs `window.__audit()` in each: horizontal scroll of the page and of `#main`, content beyond the viewport, sibling boxes that intersect, grid cells whose atomic content (chip, flex row) spills into the next cell, text clipped by an ellipsis with no title, what widens `#main`, and native tables that need sideways scroll. Screenshots were taken at several widths and read by eye as well; the built-in browser's own `resize_window` was used for the mobile and tablet presets (see "Not verified").

- Widths: 375 (phone), 768 (tablet), 1024, 1280, 1440, 1920, 2560.
- Themes: dark everywhere, light at 375, 1024, 1440, 2560.
- Data sets: `varied` (60 services, 30 devices, 120+ alarms; every health state; reliable and low-confidence identity; 1 to 8 devices per service; up to 7 device tags; names from 1 to 130 characters; 80-character `where` paths; alarms with 8 PIDs, 12 flaps; users and channels with 60-character names), `few` (3 services, 2 devices), `empty`, `many` (600 services, 400 devices, 800 alarms, 120 users, 400 audit rows).
- Densities: compact everywhere, wall at 1280 and 1920, comfortable with a collapsed rail at 1024 and 1440.
- Pages (33 routes): Overview; Services; Service detail (Issues, Members, Alarms, History, Path flow, Metrics); Devices; Device detail (Overview, Services, Alarms, Health, Interfaces, Processes, Licences); Alarms (raw and Incidents); Notifications (Rules, Channels, Maintenance and silences, Delivery log); the channel dialog (375, 768, and short windows of 420 and 500 px height); Admin (System health, Users, Audit log, Alarm policy, Alarm masks, Service identity, Programme overrides, Service grouping, Data and retention); Reports; Alarm audit.

Runs: 726 page-and-width audits before the fixtures of History, Health, Thumbnails, Identity and Programme overrides were added (those tabs had shown an error or an empty state until then, so they were not really exercised), then 462 audits with all of them present (dark at the seven widths, light at 375, 1024 and 1440, wall at 1920, `many` at 375 and 1280, `empty` at 1280). Result of the last full run: no overlap, no page-level horizontal scroll, no content beyond the viewport, no clipped atomic content and no clipped text without a tooltip, with one exception found by it and fixed afterwards (defect 15, re-checked at 375 and 600 only). What remains is deliberate: tables inside a card that scroll sideways (see "Left as is"), and the wall-density case below. The built-in browser's `resize_window` presets (mobile 375x812, tablet 768x1024) were used on the harness page itself for the Services and the eight main pages (audit clean; light theme).

## Defects found and fixed

| # | Page and width | Data | Cause | Fix |
|---|---|---|---|---|
| 1 | Services at 1024 to 1700; Overview, Devices, Alarms at their narrow widths | any | Column sizes were `fr` shares with minimum 0 (see Root cause): Health badge overlapped the name, chips cut off, no sideways scroll | `minSize` per column, rows at least as wide as the minimums, sideways scroll in the card, `hideOrder` (above) |
| 2 | Services 1280 | low-confidence identity | "Low confidence" chip wider than its column | Identity min 118 px (measured 105 plus padding) |
| 3 | Services, Overview | protected service on its backup | Protection chip plus ON BACKUP chip (211 px) in a column of 170 px; the second chip was cut ("ON E") | Protection min 215 px; on the Overview the marks live in the name column, min 340 px |
| 4 | Overview 1280 and below | long channel id, protection marks | The name link shrank to "C..." because the chips and the channel id did not give way first | Link `min-w-[5rem] shrink`, channel id `shrink-[4]` so it gives way first, chips keep their size; same in the Services lists |
| 5 | Devices, 1024 and below | any | The three reachability chips (289 px) were cut ("Host" only) in a 170 px column | Reachability min 297 px |
| 6 | Devices | disabled device with a secondary name | "Disabled" chip spilled out of the name column | name link and secondary name shrink, chip does not |
| 7 | Alarms | flapping alarm | Severity chip with the flap count ("Critical, 12x") ran into the Alarm column | Severity min 130 px |
| 8 | Overview, Services | long issue title | `IssueTitle` was an `inline-flex` box that never shrank to its cell: hard clip with no ellipsis | `max-w-full` on it, so its text truncates with an ellipsis |
| 9 | wall density, any table | any | Minimum widths in px do not grow with the 1.5 x type of the wall density: chips clipped | minimums are emitted in `rem` and the hiding test scales with the root font size |
| 10 | 768 and 375, every page | any | The expanded rail (220 px) stayed at 220 px: 548 px of content at 768, 155 px at 375 | Below `lg` (1024 px) the rail is the 56 px rail whatever the preference says (labels stay in the accessible name, badges move onto the icons); the collapse button is hidden there |
| 11 | Overview at 375 | activity with a long device name | The activity row (time, kind, device chip, text) was a non-wrapping flex row 100 px wider than the screen: page scrolled sideways | the row wraps, the text has a 12 rem minimum |
| 12 | Services, Alarms, Notifications Delivery log at 375 | long device or channel name | A native `<select>` is as wide as its longest option: the filter bar widened `#main` by 114 to 264 px | `SelectFilter` may shrink (`min-w-0 max-w-[24rem] truncate`) and carries the chosen option as its title |
| 13 | Notifications, Maintenance at 1024 and below | any | The calendar strip's day labels ("Thu 19 Nov") were clipped in 46 px columns | label "Thu 19", month in the tooltip |
| 14 | Admin Users and Audit log at 768 and 375 | 60-character user name | An unbreakable user name made its column 447 px wide and pushed Actions out of sight | `wrap-anywhere` on the user name and the actor |
| 15 | Admin, Programme overrides at 375 | long service name in the picker | the two `<select>` of the form were as wide as their longest option (4 px of page scroll); the "Created" column kept a 440 px user name | selects `max-w-full min-w-0`, `wrap-anywhere` on the creator |
| 16 | every table | clipped text | No tooltip for text cut by an ellipsis | hover title in `DataTable` (above), plus explicit titles on the issue title, devices and service names |

## Left as is, and why

- Wall density at a window of 1280 px (type 1.5 x, so 853 px of 16 px-type): the Metrics tab's signal-chain strip (`ChainStripView`) switches to its wide grid at the `lg` breakpoint, which is in px and does not scale with the type size, and its value buttons then stick out of the page by about 120 px. A wall screen is 1920 px or more (clean at 1920); the combination was only found by the sweep. The fix is a breakpoint that follows the density, which touches every `lg:` in the app and is not done here.
- At 375 px (phone) the lists keep their core columns and scroll sideways inside the card. A card layout for phones would be a redesign; the wall screens and desktops are the target of this product.
- Native tables in Notifications, Admin, Service Members and the Metrics tables scroll sideways inside their card when a name is very long (up to about 200 px at 768, less at 1024). They have their own wrapper (`overflow-x-auto`), nothing overlaps. Wrapping their long cells is cheap, but each is a separate small design decision; not done here.
- The numeric badges of the 56 px rail (collapsed, or below 1024 px) cover part of the icon for three-digit counts ("115"). This is the existing collapsed-rail design, unchanged.
- The device-tags column of the channel list is the first to go: it is shown from a window width of about 1750 px (with the rail expanded); below that the tags are on the service and device pages.

## Not verified

- Real devices and real data: everything above is the synthetic fixture set in an in-memory fake backend; names and counts of the lab, a real device list, real alarm volumes and the real thumbnails were not used (the lab was off limits).
- Only the Chromium of the built-in browser. Firefox and Safari were not tried (a native `<select>` and the `wrap-anywhere` utility are the places where they differ most).
- Touch input and the on-screen keyboard; print and the print theme of the Reports.
- Pages and dialogs that were not opened: the login page, the chart focus page (`/chart/...`), the component catalogue (`/dev/components`), the alarm drawer, the HA groups, device form, import and readiness dialogs, the PID windows, the thumbnail images themselves. Only the notification channel dialog was opened (375, 768 and short windows of 420 and 500 px height: it scrolls inside the dialog).
- The sweep reads the DOM; contrast, focus rings and the overall look were judged on screenshots of the pages named above, not on all 726 + 462 audits.

## Tests

New or changed (vitest): `DataTable.test.tsx` (minimum widths and template, `columnsToHide`, hiding in header and rows, sideways-scroll width, wall-density scaling, unknown width keeps all columns, tooltips for clipped cells and headers, own title untouched), `ServicesPage.test.tsx`, `VdcmsPage.test.tsx` and `AlarmsPage.test.tsx` (which columns go at which width), `Rail.test.tsx` and `app.test.tsx` (the rail is 56 px below `lg`, `lg:w-55` above it), `SelectFilter.test.tsx`, `CalendarStrip.test.tsx`. Layout itself cannot be tested in jsdom; the browser audit below covers that.

Results at the end of the review: `npx tsc -b` (what `npm run build` runs; plain `tsc --noEmit -p .` checks nothing because `tsconfig.json` only has references) clean, `npx eslint src` clean, `npm run build` ok, `npx vitest run` 3550 passed and 1 failed: the known `MetricsPanels` keyboard test under full-suite load, which passes alone (58 of 58).

## How to re-run

```
cd web
npx vite --config .responsive-harness/vite.config.ts        # http://127.0.0.1:5198, nothing else needed
```

- `http://127.0.0.1:5198/?route=/services&data=varied|few|many|empty&theme=dark|light&density=compact|comfortable|wall&rail=collapsed`: the real app at any route. `window.__audit()` in the console lists the defects of what is on screen.
- `http://127.0.0.1:5198/sweep.html`: in its console, `window.runSweep('a', {widths:[375,1024,1440], theme:'dark', data:'varied'})`, wait about 50 s per width, then `window.summ(window.SWEEPS.a.result)` (empty means nothing found; `table-needs-sideways-scroll` is informational). `window.view({w:1280, route:'/services'})` shows a page at that CSS width, scaled to the window, for a screenshot.
- Do not edit `src/` during a sweep: the dev server reloads the page and the sweep is lost.
- Stop the server when done. The harness is not imported by `src/` and is not in any tsconfig; delete the folder or keep it as the check for the next layout change.
