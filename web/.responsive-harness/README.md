Responsive-layout harness (docs/UI_RESPONSIVE_REVIEW_2026-11-19.md). Not part of the product: not imported by src/, not in any tsconfig.
Mounts the REAL app (router, pages) on the in-memory fake backend of src/test with synthetic fixtures (data.ts). No network, no real devices.
Run: cd web && npx vite --config .responsive-harness/vite.config.ts   (http://127.0.0.1:5198)
  /?route=/services&data=varied&theme=dark&role=admin
  data = varied (default, ~60 services) | few (3) | many (600) | empty
  route = any app path, e.g. /services, /services/s1, /devices, /alarms, /notifications, /admin, /reports, /alarm-audit
  window.__audit() in the page console: lists horizontally overflowing elements, truncated text without a title, overlapping siblings.
  /sweep.html: window.runSweep(name, {widths, theme, data, density, rail}) audits every route in window.ROUTES at exact CSS widths (iframes); window.summ(window.SWEEPS[name].result) prints the defects; window.view({w, route}) shows one page scaled for a screenshot. Do not edit src/ during a sweep (the dev server reloads the page).
  Firefox and WebKit (Playwright): run one width per browser context. After about three full passes in one Firefox page, new iframes stay on about:blank (connections to the dev server run out); that is the harness, not the app.
