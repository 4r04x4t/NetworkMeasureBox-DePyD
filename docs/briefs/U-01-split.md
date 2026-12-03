# U-01 implementation split (general build)

The accepted brief (`pkg/U-01:docs/briefs/U-01.md`, section 14) splits the work by kind (U-01a runtime, U-01b look,
U-01c build, U-01d browser runner). It was written before S-01g existed and before the router got its own web page
(RT-WEB-1/2), which already built a part of U-01c (`tools/webbuild`, `internal/web/ui`) for the router. The
orchestrator's decisions of 2026-12-03 fix the order for the general build:

- the general UI talks to the S-01g API only (`/api/auth/login` with JSON `{username, password}`,
  `/api/auth/session`, `/api/auth/logout`, the `X-NMB-CSRF` header from the session answer on every POST, JSON
  bodies);
- the router keeps the lite server and its UI unchanged: `web/` and `internal/web/ui/dist` stay the router's; the
  general UI is separate (`web/general/`, embedded by `internal/web/gui`);
- the live stream `/api/stream` (S-01g-3) is coded against its contract (F-04e 4.12, S-01g D7); when it is absent
  the shell polls;
- the first pages are the ones the lite page has: dashboard, speed results (start test, settings), outages;
- owner 2026-12-03: default login admin/admin on the general build, changed at the first login: the shell shows the
  change-password screen when the session answer says `must_change_password` (server side: a later S-01 package).

## Parts

| Part | Content | Needs |
| :--- | :--- | :--- |
| **U-01-1** (this step) | `web/general/`: shell (session, login with user name, change-password screen, CSRF, JSON client with the F-04e error body, logout, page addresses with the History API and `?lang`, one stream per tab with polling fallback, hidden tab stops all), AMOLED tokens of brief 4.4.2, pages `/`, `/speed`, `/speed/settings`, `/outages`, all 11 languages; `tools/webbuild` reused with `-testdata ""` (no mirror); `internal/web/gui` (embed, `ui.LoadFS`); budgets `pc_pi`; JS unit tests; Go tests that S-01g serves the general shell | S-01g (int/4) |
| U-01-2 | `spec/ui/pages.json` with the brief's whole page table and `legacy_screen`, `tokens.json`, `fonts.json`, `icons.json`; the remaining scanners of brief 6.5; Brotli copies (O-8) and the esbuild decision (O-6) | F-04 merged, C-06 bundles |
| U-01-3 | rest of the shell: footer with licence and disclaimer (P-08), help and chapter view (P-12), language page, not-available view per feature, dialogs, toasts, notices, scroll restoration, `/logout` page | P-08, P-12, S-02 `available` |
| U-01-4 | the browser runner (brief 10.2/10.4: Chromium and Firefox, CSP violations, layout shift, phone sizes, contrast) | F-06 (B-8) |

Data routes of the first pages that F-04e has no row for, or whose S-02/S-03 owner is not built, are listed with
their shapes in the U-01-1 report as wiring for `fulld`; the pages show the box's error text when a route is absent
(nothing invented).
