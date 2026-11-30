THROWAWAY design harness for docs/DESIGN_REDUNDANCY_VIEW.md. Not part of the product: not imported by src/, not in any tsconfig.
Run: cd web && npx vite --config .design-harness/vite.config.ts   (port 5199)
  /index.html?case=goldplaza&theme=dark   the REAL flow view (product components) of a fixture (redundancy: the signal lanes; `?redview=` is ignored now)
        &bare=1   only the flow, as wide as the window (for screenshots at a container width)
        cases: goldplaza, goldplaza_backup, goldplaza_degraded, goldplaza_lost, goldplaza_carrylost, goldplaza_nofeed, samename, samename_backup,
        many, many_fallback, nested, merge, merge_lost, alternates, alternates_idle, idle, bothlost, mux, goldplaza_outbackup,
        goldplaza_tsbackup_outmain, goldplaza_twobackup, lab_soccer, lab_gp, lab_gp_own   (fixtures of src/test/groupFixtures.ts)
  /mock.html?design=A&case=goldplaza       the original design mockups (kept for comparison; the product has only design C since 2026-11-12)
Delete the whole folder when the designs are decided.
  /identity.html?view=list|headers|recent|one&theme=dark|light   the service identity and protection mockups (docs/mockups/identity_*.png): the REAL ChannelTable, ServiceHeader and TrailBar on fixtures of the five states (src/test/redundancyFixtures.ts); &open=1 opens the protection popover with view=one
  /endpoint.html?view=tiles|flow|panel|members|places&theme=dark|light   the network-endpoint mockups (docs/mockups/endpoint_*.png, docs/DESIGN_STREAM_ENDPOINTS.md): lookalike markup with the product classes, no fixtures
  /index.html?case=endpoints|endpoints_xcoder|endpoints_xcoder_old|endpoints_pages&theme=dark|light   the REAL product components with network endpoints (docs/DESIGN_STREAM_ENDPOINTS.md): the signal lanes, the flow, the Selected panel, the Members tab, the alarms, the thumbnails
        &view=table   the table view of the Path tab;   &select=<row id>   click that block;   &tab=members|thumbnails|path   &route=/alarms   another page (the cases endpoints_pages and endpoints_xcoder carry members, alarms, thumbnails)
  /pid-real.html?case=endpoint&theme=dark   the PID window of a RIST listener with its network endpoint in the header
  /narrow.html?src=<url-encoded path of a harness page>   the same page in a true 375 px frame (the headless window of a browser is wider than that)
