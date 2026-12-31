# Menu bar: dark themes

## Purpose

The colors of the owner's screens and the choice of a dark theme on this Mac
(decision "2026-12-24 — Dark themes"). The phone's side is rc-themes.md. Part
of the menubar module.

## Rules

- menubar.R267: One table. `theme_table.go` is the only place that has a color
  of the owner's screens: four dark themes (Graphite, the default; Slate; Umber;
  Felt), the light appearance, and what every dark theme has alike. From it are
  generated the popover's CSS and list of themes and the phone's `Themes.swift` (`CUEJACK_UPDATE_THEMES=1 make test
  PKGS=./internal/menubar RUN=TestThemeFilesAreTheTables`; the same test fails
  when one is stale); the
  card's table, the menu bar icon and the island read it, and the icon's files are checked against it exactly. A theme is one entry.
  Every theme keeps, computed from the table: text 4.5:1 and marks and control
  edges 3:1 on each surface they lie on (in dark, `fail` is no text on
  `chip`, nor `text3`, `brand`, `caution` or `fail` on `raised`), meanings 15 degrees of hue apart, levels that grow lighter, neutral
  surfaces. No color is written elsewhere, but for a mask, a QR code, a
  maker's logo, the mark's white card, the people of a table and the fixed set of
  the terminal's cards (`shared/look.jsx`, `cards.js`). Tests:
  `TestThemeFilesAreTheTables`, `TestThemeMeasures`,
  `TestNoColourOutsideTheTable`, `TestFieldHints`, `TestBadgeIsTheTables`,
  `TestPopoverCardsAreTheTables`.
- menubar.R268: The choice. Settings › Appearance has "Dark theme": four small
  pages, each in its own theme (page, card, a line of text, a card of the brand,
  a need's and one at work), the name below, the brand's ring on the chosen one.
  A press changes the open page at once, keeps the focus, and sends `theme`,
  which the menu bar process itself takes, also without a daemon: it writes the
  id to `menubar-theme` in the state directory. It is no daemon setting and is
  not synced or sent to another machine. The process reads the file before it
  loads the page and writes the theme on the page's root, so the first frame has
  it, also when WebKit's process starts again; a missing file, or one that names
  no theme, is Graphite. A failed write says so in the error line, and the page
  keeps the theme until Cuejack quits. A theme moves nothing and changes no word
  and no pixel of the light appearance; there the picker works too, and a line
  says "Used when this Mac is in the dark appearance." The island and the menu bar
  icon do not follow the choice: they have the default theme's state colors on
  their own grounds. Tests: `TestThemeStore`,
  `TestPageHasTheTheme`, `TestWebOfflineRefusesDaemonActions`,
  `themes-render.cjs`.

## Code map

- `internal/menubar/theme_table.go`: the values.
- `internal/menubar/theme.go`: `ThemeStore`, `Page`.
- `internal/menubar/appkit/run_darwin.go`: reads the choice, loads the page with
  it, keeps a new one.
- `internal/menubar/web/index.html`: the generated CSS, `themeRow`.
