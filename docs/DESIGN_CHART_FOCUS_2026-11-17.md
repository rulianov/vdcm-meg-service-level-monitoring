# Chart focus view: expand any chart to look at it alone

2026-11-17. Owner's request: "look into the ability to expand graphs under Metrics. If I want to open one in a bigger window, can it be a pop-up or a new tab or whatever is the best UI design. For instance, if I want to look at the Alarm timeline, can I expand it and focus only on that graph. Do the same for all applicable graphs."

Status: implemented in `web/` (React 19, TanStack Router). No Go file and no other document was touched. There is no monitor user guide in the repository (the an internal note that is not part of this repository*` files review the vendor's DCM guide), so nothing else lists the feature; `docs/UI_DESIGN.md` §4.3 stays as it is and this document is the spec of the addition.

## 1. What was found: every place that draws a chart

All of them are drawn by a handful of components. `MetricChart` is the one component of every metric chart; it dispatches on `view` to the uPlot chart (`line`, `events`, `lanes`) and to three DOM charts (`state`, `bar`, `share`).

| Chart | Where | File | Focus view |
|---|---|---|---|
| Alarm timeline (lanes, picker) | service and device Metrics tab, Summary | `alarmTimeline/AlarmGraphs.tsx` (`AlarmTimelineSection`) | yes |
| ETR 290 P1, P2, P3 (chips, notes, lanes) | same, one panel each | `alarmTimeline/EtrGraph.tsx` (`GroupSection`) | yes, each |
| Service overview (every block on one chart, line / dots / lanes) | service Metrics tab, Summary | `metrics/OverviewPanel.tsx` (`OverviewChart`) | yes |
| Section panels: line, dots, lanes of events, state timeline (Main/Backup, Up/Down), bars (Up Time), share donuts (Lost / TS) | service and device Metrics tab, every section | `metrics/explorer/SectionView.tsx` (`PanelChart`) -> `MetricChart` | yes, each |
| CPU load, cores in use (compact on the Overview, normal in the History) | device Overview and Health tab | `vdcmHealth/CpuCharts.tsx` -> `MetricChart` | yes |
| History charts (memory, load, disk, temperature, time offset ...) | device Health tab | `metrics/MetricsBlock.tsx` -> `MetricChart` | yes |
| Health band (health over the period) | service History tab | `history/HealthBand.tsx` | yes |

Skipped, and why:

- Tile sparklines of the device Health tab (`vdcmHealth/Sparkline.tsx`, 120 x 28 px, no axes; the numbers are in the tile and in the history charts below) and the sparklines of the connection roster and of the signal-chain strip (`ConnectionRoster`, `ChainStripView`): a sparkline in a table cell has nothing more to show when it is bigger; the chart it summarises has the button.
- Maintenance calendar strip (`notifications/CalendarStrip.tsx`): not a Metrics chart, hidden from assistive technology because it repeats the table under it.
- Path diagrams (`path/DeviceFlow`, redundancy lanes; xyflow): a topology, not a time chart.
- Counter tiles and the incident drawer's timeline (a list of events).

## 2. Design

**Direction: a large overlay dialog, with its address, and a page of its own for "new tab".** Justification:

1. A chart is looked at to answer a question about it; the page behind is the context the reader returns to (scroll position, folded sections, filters). An overlay keeps all of it, a new tab by default would not, and costs a second login-bound load of the whole app.
2. A new tab is still wanted for a second screen or a link to a colleague, so it is offered inside the overlay ("Open in new tab") rather than instead of it.
3. The overlay is the same React element as the chart in the page, drawn once more: same data, same time window, same props. Nothing is requested again, nothing polls more (verified: the request count is unchanged by opening it).
4. State the reader changed is held above the two copies, so both agree: the hidden lines of a legend (`FocusableChart` holds them and the chart reads them from context), the alarm picker, the ETR chips, the overview's fold chips (all held by the component that renders the copies).
5. The address says which chart is open (`?focus=<id>`): the browser's Back button closes it, a reload reopens it, and the link can be shared. Opening pushes one history entry, Close and Esc go back over it, so the history is as it was.
6. One wrapper, `FocusableChart`, gives the feature to every chart; a chart only renders `<ExpandButton />` in its header. `MetricChart` takes one optional prop (`focus`), so all six metric views get it from one place.
7. A page of its own (`/chart/<service|device>/<id>/<chart id>`) holds the subject, the chart and (in the search, like every page) the time window. It finds the chart again from the catalogue: the same sections, panels, colours and connection filter the tab uses. It has a Back link to the tab the chart came from.
8. Keyboard shortcut: none. `/`, `[`, `]`, `Ctrl+K` (Metrics tab), `g o|s|a|d|r`, `t z|a|t|arrows`, `Alt+arrows`, `j`, `k`, `a`, `Esc` are taken (`app/shortcuts.ts`, `explorer/Explorer.tsx`); the button is a native button in the tab order, which is enough, and a new key would be one more to remember and to collide.
9. Phone: the overlay is the whole window; above 640 px it leaves a 16 px margin and a border. Charts resize with their container (the existing `ResizeObserver` of each chart) and the plot height follows the height of the window.
10. Rejected: a browser pop-up window (blocked by default, loses the theme and the session state, unreachable by keyboard) and a drawer (it is narrow by design; a chart wants width).

### 2.1 Behaviour

- **Expand button**: an icon button (`Maximize2`) at the right end of the chart's header, after the CSV download. `aria-label="Expand <chart title>"`, tooltip "Expand: show only this chart, large", `aria-haspopup="dialog"`. Shown in loading, error and empty states too, so the header does not change when the data arrives.
- **Overlay**: Radix Dialog (`ChartFocusDialog`), `z-30` (under the alarm drawer, `z-40/50`, which a bar of the alarm timeline can open from inside it), scrim, header with the chart's name, "Open in new tab" and Close. Focus is trapped, the page behind is inert and does not scroll, Esc and the Close button close it, focus returns to the Expand button (also after a reload, when it was never focused: to the same button if it is there).
- **What is bigger**: the plot of a line or dot chart takes the height of the window (window less 250 px, at least 280 px; 180 px in the page); the lanes of the alarm timeline and of the ETR groups are half as tall again and use the height instead of scrolling in a 320/360 px box; the state timeline rows are 48 px (24), the bars 24 px (14), the share ring 260 to 520 px (150), the health band 80 px (24). Width is the container's.
- **What is the same**: title, context line, legend and its toggles, tooltip, drag-zoom (it zooms the shared window of the page, so both copies follow), CSV, series table for screen readers, loading / error / empty states, dark and light themes (tokens only).
- **What is not offered in the overlay**: the incident popover of a click on an incident strip. It belongs to the page behind the (inert) overlay and would open under it. The strip is drawn and the note "N incident periods marked" is there, as text. The Metrics tab has it.
- **Address**: `?focus=<id>` on `/services/$id` (Metrics and History tabs) and `/devices/$id` (Overview, Health and Metrics tabs); the page validators keep it only where a chart has it, and the router drops it with the tab. On the Metrics tab an address that names a section panel opens that section (and "More charts") once, so a reload or a shared link finds the chart.
- **Close**: Back when the current history entry is the one opening pushed; otherwise (a reload with `?focus=`, or the reader zoomed in the overlay, which pushes the zoomed window) the parameter is replaced away in place, so Back never undoes the zoom by surprise.
- **Page of a chart**: `/chart/$kind/$id/$chartId`, `kind` is `service` or `device`. Search: `from`, `to`, `tags` (like every page), `tab` (where it came from; Back returns there), `at`, `alarm` (the alarm marker). It shows "Back to <tab>", the chart's name as the page heading, the window in words (the line the Metrics tab has; the History 24 h line for the health band), and the chart large, with no Expand button. Minimum role: viewer, like the pages it comes from. Drag-zoom there changes the window of the address (Back undoes it). The tab title is "Chart".
- **"Open in new tab"**: a link (`target="_blank"`, `rel="noopener noreferrer"`) to that page for this subject. The window travels in the address like on any link; a chart whose page keeps its range elsewhere (the device Health tab's own range selector, the History tab's default 24 h) passes its range explicitly.

### 2.2 Chart ids

| Id | Chart | Subject |
|---|---|---|
| `alarm-timeline` | Alarm timeline | service, device |
| `etr:p1`, `etr:p2`, `etr:p3` | ETR 290 group | service, device |
| `overview:<family>` (`ts-bitrate`, `cc-errors`, ...) | Service overview chart | service |
| `panel:<panel id>` (`ts-cc-bitrate`, `host-cpu-load`, `ts-cc-errors-src`, ...) | Section panel (line, dots, state, bar, share) | service, device |
| `metric:<catalogue key>` (`host.mem_available`) | History chart of a device | device |
| `health-band` | Health band | service |

Ids are validated (short text); an id that is none of these is "Chart not found". An id that is well formed but names a chart the subject does not have (a panel not in the catalogue, an overview chart of a device, an ETR group that does not exist) is "Chart not found" too.

## 3. States

| Situation | What the reader sees |
|---|---|
| Overlay, data still loading / store failed / no samples | The chart's own placeholder or "History unavailable" with its reason, in the large frame |
| Overlay, data refetching (live window) | The chart updates in both copies from the one poll; the stale dimming of the page applies |
| Reload with `?focus=<id>` | The overlay opens when the chart is on the page (its section is opened first, once); an id that no chart on the page has opens nothing |
| Page of a chart, catalogue loading | Page heading "Chart", back link, a skeleton |
| Page of a chart, data loading | The chart's skeleton at full height |
| Page of a chart, catalogue / answer failed | "Could not load ..." with the reason and Retry, and the back link |
| Page of a chart, service or device unknown (404) | "Chart not found", "does not exist (any more)", Back link |
| Page of a chart, chart unknown, wrong subject, bad kind | "Chart not found", Back to the tab (to Overview when the address names no service or device) |
| Page of the health band, nothing recorded in the window | "No health history in this window" (not a healthy service) |

## 4. Accessibility

- Native button, in the tab order, named "Expand <title>"; the dialog is named by the chart ("<title>"), described ("Only this chart, large ... Esc closes it"), focus-trapped (Radix), the page is `aria-hidden` and inert while it is open, focus returns to the button.
- Close button "Close", title "Close (Esc)". "Open in new tab" is a real link.
- Nothing is colour alone that was not before: the series table (`sr-only`), the legend, the state words and hatches, the lane labels are the same components.
- Motion: the overlay uses the app's existing fade (`fade-in`, as the drawer); the stylesheet's reduced-motion rule applies.
- Contrast and themes: tokens only (`bg-raised`, `border-line`, `text-fg-2`, `bg-scrim`); checked in dark and light, at 375 px and at desktop width.
- The two copies carry the same accessible names (the page copy is hidden from assistive technology while the overlay is open), and no `id` is duplicated (the sections that used `aria-labelledby` with a fixed id use `aria-label`).

## 5. Implementation

New, `web/src/features/metrics/chartFocus/`: `FocusableChart.tsx` (the wrapper), `ChartFocusDialog.tsx` (overlay and "Open in new tab"), `context.tsx` (`ExpandButton`, `useChartFocus`, shared legend state, window height), `useFocusParam.ts` (the address, with a local-state fallback without a router), `ids.ts`, `validate.ts`, `search.ts`, `FocusPage.tsx` (the page, Back link, not-found), `FocusedCharts.tsx` (finds each kind of chart again from the subject and the window).

Changed: `MetricChart.tsx` (`focus` and `expand` props, shared legend, header button), `ShareChart`, `StateBar`, `StateTimeline` (header button, sizes), `AlarmGraphs.tsx`, `AlarmTimeline.tsx`, `EtrGraph.tsx` (wrapper, button, `only` group, `EtrGroupFocus`), `OverviewPanel.tsx`, `MetricsBlock.tsx`, `CpuCharts.tsx`, `explorer/SectionView.tsx`, `explorer/Explorer.tsx` (opens the section of `?focus=panel:`), `explorer/state.ts`, `HealthBand.tsx`, `HistoryPanel.tsx`, `MetricsPanels.tsx` (`useMetricsView` exported, `subject`), `services/search.ts`, `vdcms/search.ts`, `app/router.tsx` (the route), `app/useDocumentTitle.ts`, `timeWindow/timeSupport.ts` (the route's row of the window table), `dev/ComponentCatalogue.tsx` (two demos).

## 6. Known limits

- The device Health tab keeps its range in the page, not in the address (existing behaviour): a reload with `?focus=` there shows the default hour; "Open in new tab" carries the range it had.
- A split overview chart ("Split rows") shows all its rows in the overlay with one Expand button; its page shows the unsplit chart (the split is not in the address).
- The page of a section panel reads the connection filter of the tab from the browser's storage, so a new tab in the same browser shows the same filtered chart; another browser shows all connections.
- Two charts with the same id on one page would both open (the dev component catalogue shows a dark and a light copy of the ETR graph; its demo ids carry the theme).

## 7. Test plan (all in `web/`, `npx vitest run`)

- `chartFocus/FocusableChart.test.tsx` (wrapper): button name, tooltip, keyboard; opens a dialog named by the chart with a second copy marked as focus view and the window's height; Esc and Close close, focus returns; focus trap and inert page; shared legend state; phone/desktop classes and description; passes through when already focused; only the asked chart opens. In a router: address gets the chart (a new entry), closes back over it, Back and Forward, reload with `?focus=`, Close then replaces; a zoom in the overlay is not undone by Close; the "Open in new tab" href, `target`, `rel`, tab, marker and range in it; no link without a subject or router.
- `chartFocus/MetricChartFocus.test.tsx` (one block per chart type): line, dots, lanes, state, bar, share: the Expand button exists (none without a focus id), the overlay shows the same chart (series, legend, rows, ranked list), bigger (plot height, row height, ring size), hidden lines shared, error state, incident popover left to the page, CSV kept.
- `chartFocus/ChartFocusPages.test.tsx` (whole application): alarm timeline, each ETR group, section panels (line, dots, donut, bar, state timeline, folded section from the address), overview, device Metrics tab: button, overlay content, no second request, address, Back/reload, picker and chip state shared, drawer above the overlay. The page of a chart: line, donut, dots, state, alarm timeline, ETR group, overview, device panel, frozen and live windows, reload, Back to the tab; "Chart not found" for unknown panel, id, group, overview chart, wrong subject, unknown service, bad kind.
- `chartFocus/ids.test.ts`: ids, validation, the focus parameter in both page validators, the page's search.
- `vdcmHealth/VdcmHealth.test.tsx`: History and CPU charts of the Health and Overview tabs, link with the page's own range, reload with `?focus=`, the page of a `metric:` chart, not found.
- `history/HistoryPanel.test.tsx`: health band button, overlay, request count, link, reload, the page, empty window, device not found.
- Changed existing tests: three assertions of `metrics/MetricsPanels.test.tsx` counted all buttons of a chart; they now count the legend list (the header has the Expand button besides). `app/useDocumentTitle.test.ts`: the page title of a chart. `timeWindow/timeSupport.test.ts` needed no change: it walks the router and found the new route's row.
