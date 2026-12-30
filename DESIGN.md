# AI-Intune interface system

## Direction

The admin center follows [the Intune reference contract](docs/INTUNE-UI-REFERENCE.md):
a dark product bar, neutral workload rails and compact evidence tables. Preserve
status meaning, permissions, review steps and audit behavior when changing layout.
The public `site/` landing page has its own marketing layout.

## Source of truth

`internal/web/templates/styles.html` owns shared styles and tokens. `base.html`
owns the authenticated shell. `account-layout.html` uses the same styles for sign-in,
setup, MFA and account management; standalone Go templates use `web.NewAccountTemplate`.
Styles are embedded in the binary as one `<style>` element. Templates and Go-built
HTML carry no `style` attributes, so the console Content-Security-Policy allows that
stylesheet by its sha256 hash, computed at start-up, and nothing else. The terminal
page keeps `style-src 'unsafe-inline'` because xterm.js writes its own styles at run time.

## Color and type

Reuse the existing neutral palette: `--topbar` #323130, `--canvas` #faf9f8,
`--surface` #fff, `--ink` #201f1e, `--dim` #605e5c and `--line` #e1dfdd.
`--accent` #006fc9 is for links, selected navigation and primary actions.
`--danger` #b42318 (hover `--danger-hover`) is for destructive actions only.
Green, amber and red indicate status only; always include a text label.

Use `--font-ui` (system UI with Traditional Chinese fallbacks), 14px body with
1.6 line height, 12–13px metadata, 18px section headings and 28px page titles.
Reserve 32px tabular numerals for summary counts. Allow identifiers and evidence
to wrap; use monospace for protocol values, never as the general interface font.

## Components

- `.page-heading`: title, short description and `.command-bar` with one primary action.
- `.panel`: bounded evidence or form section. `.table-panel`: edge-aligned ledger.
- `.filter-panel`, `.filter-row`, `.filter-states`: labelled list filters, separate
  multi-select states, explicit submit and clear actions.
- `.button` / `button`: primary; `.secondary`: supporting action; `.danger`: destructive.
  Filter submission is outlined. Controls, the language switch included, are 36px on
  desktop and 44px on mobile.
- `.disk-form`, `.enrollment-form`, `.action-form`: shared form patterns. Checkboxes
  and radios retain their intrinsic size. Actions do not stretch on desktop.
- `.empty`: concise empty state. Alerts retain a readable message and next action.
- `.table-scroll`: horizontally scrollable wide data within the page boundary.
  Give interactive tables a region label and keyboard focus with `tabindex="0"`.
- `.facts`: aligned definition lists for review and evidence pages; labels and values
  become stacked pairs on phones. Preserve full identifiers and long reasons.
- `.panel-stack`: consistent spacing between independent sections. `.row-actions`:
  compact related table actions. Do not introduce alternate card/KPI class names.

## Layout and elevation

Use the 4/8/12/16/24/32px spacing tokens, a 4px radius, and border-separated surfaces.
Panels and metrics have no shadow; the product bar supplies the main elevation.
The content region is capped at 1600px. The desktop rails are 196px and 188px.
Device lists put metrics, filters and rows before supporting overview evidence.

## Responsive behavior

At 1200px, use narrower rails and two-column summary tiles. At 1100px, the workload
rail becomes a horizontally scrollable row above the content. At 760px, the primary
rail becomes a scrollable row too, forms stack, inputs use 16px text with 44px
controls, the brand mark hides and page titles are 23px. There are no other
breakpoints. Keep two summary tiles per row on phones. Wide ledgers scroll inside
panels; the document must not overflow at 390, 768 or 1440px.

## Guardrails

Use the established templates and classes before introducing new styles. Never add
a `style` attribute: name a class in `styles.html` for what the part is (a fixed
evidence-table column width is `.col-N`), and draw a measured value, like the
check-in strip, with SVG geometry attributes. `TestTemplatesCarryNoStyleAttributes`
and `TestProductionGoHTMLCarriesNoStyleAttributes` fail on a new one. Avoid nested decorative cards, disabled
unavailable actions, fabricated metrics and implementation language in product copy.
Keep navigation localized; do not relabel untranslated evidence as English.
`navPlaces` in `internal/web/navigation.go` places every page in one of the eight workloads and
names its rail item; a rail lists only pages of its own workload, and labels come from the catalog.
A workload rail lists each page once. Do not add an item for a section of a page, and give a
workload with one page of its own no workload rail; `TestWorkloadRailsListEachPageOnce` fails on either.

## Review

Run the Web and Hub tests with a disk-backed `TMPDIR`. Export real rendered fixtures:

```sh
CLAWCTL_INTERFACE_PREVIEW_DIR=/path/on/disk go test ./internal/web -run '^TestInterface(Populated)?Preview$' -count=1
```

Open the exported HTML in a browser at 390, 768 and 1440px. Check populated and
empty lists, long identifiers, form focus, checkboxes, review flows and account pages.
Include populated sign-in sessions, administrator and viewer states, channel bindings,
and review confirmations. `TestDeepDiskScreenshotFixtures` exports disk reports with
`CLAWCTL_SCREENSHOT_DIR`; `TestAccountPagesShareResponsiveLayout` in `cmd/clawctl-hub`
exports account pages with `CLAWCTL_INTERFACE_PREVIEW_DIR`. Fixtures use an isolated
store and never access a running Hub.

The public demo comes from a sample fleet in both languages. Export and build it with:

```sh
CLAWCTL_DEMO_DIR=/path/on/disk go test ./internal/web -run '^TestDemoFleetExport$' -count=1
python3 ops/pages/build-demo.py --fixtures /path/on/disk --out site/demo
```

The demo exports every page a demo page links to, so each link opens a demo page or
CSV file. The build fails on a link to a console route the demo does not export, a
link to a missing page, Chinese text on an English page, or a form that still posts.
A new console page linked from an exported page goes into `demoFleet.pages`. The
guided tour (`TOUR` in `build-demo.py`) leads through eight pages in order. Do not
commit `site/demo`; the Pages workflow builds it.

`ops/pages/screenshots.sh` renders the console screenshots in `site/screenshots/`
that the landing page and both READMEs show. Run it again after changing one of
those pages.

## Applying the system

For a list, use heading → filters → table → pagination. For a detail page, use
heading → current state → evidence sections. For a review, show target, impact,
required confirmation and submit action. For account forms, reuse the account
layout, associated labels and existing credential autocomplete semantics.
