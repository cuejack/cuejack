# Remote Control: the phone's dark themes

## Purpose

The phone's dark theme, the font of its texts, the colors of the system's surfaces in
the app and the letters of the headings (decision "2026-12-24 — Dark themes"). The values are the Mac's table
(menubar.R267). Part of the rc module.

## Rules

- rc.R440: Settings › Appearance has "Dark theme" with the Mac's four themes in
  small (menubar.R268). A tap changes every open page at once: the theme is a
  trait of the scene, and every color of `Ink`, in SwiftUI and in UIKit's bars,
  is dynamic on it. The trait and SwiftUI's `darkTheme` are one bridged value, so
  a tab that is loaded and off screen has the new theme too. The choice is the phone's own (UserDefaults `dark-theme`),
  is sent to nobody, and is the trait's default at the next start, so the first
  frame has it; an id this build does not know is Graphite. The cards draw by
  role: `CardFace` takes `darkTheme` from its environment. The Live Activity
  runs in the widget's process, which does not see the choice: it has the
  default theme's colors, and the light set on a light Lock Screen. Tests:
  `ThemeTests.testAThemeShowsAtOnceAndStays`,
  `TestThemeFilesAreTheTables`, `CardsTests.everyFaceHasItsDrawing`; simulator
  captures `47-settings-appearance`, `48-sessions-*`.
- rc.R441: The system's surfaces take the theme's roles where they take a color.
  A list or a form (`InkList`) lies on `bg` with rows on `well`, lines in `sep`
  and a value or a footer in `text2`; a field's hint is `text2` on every ground
  (a row, a box, the composer's `raised`); a popover is `raised`; the chosen
  segment of a segmented control is `border` at 60 % under `text`; navigation
  titles are `text`; a destructive row is `fail`. Left to the system, which
  takes no color for them: the glass of the bars and their buttons, Home's search
  field with its hint, menus and the confirmation dialogs with their red action, the red ground of a swipe
  action, the track of a switch that is off and of a segmented control, the date
  picker's calendar and the keyboard. Tests: `TestNoColourOutsideTheTable`,
  `TestFieldHints`; simulator captures of Settings, a machine, Connections,
  Connected agents and its sheet, Session details and New table.
- rc.R467: The headings are in Grenze Gotisch (`Letters`): the titles
  Home, Need you and Settings on the tabs' first pages, a project's name over its card
  on Home, and the name in a conversation's bar (`NameHeading`). The Chinese characters of
  a name are in Cuejack Song SC (rc.R473), at the same size on the same base line. A name with
  a letter that neither font has, asked of the fonts themselves, is wholly in the system's,
  semibold at the same size; so is every heading if its font cannot be loaded. A name has the
  height and the base line of the system's `headline` in each font (`SystemLine`): what stands beside and below
  does not move. On one line it gets smaller to the system title's size, then it is cut.
  A tab's page keeps its navigation title: the way back says it, and it shows where the
  letters do not. VoiceOver has the text as before. The app registers the font file,
  unchanged under its own name, when the first heading is drawn, and the Chinese one at the
  first heading that has more than Latin. A new text size makes
  the heading anew: a bar does not measure it again (simulator capture `tab-titles-live`).
  Its license (SIL OFL 1.1) is in the app and in THIRD_PARTY_NOTICES.md. Tests:
  `ThemeTests.testATabHasItsTitleInItsLetters`, `ThemeTests.testANameIsAHeadingInItsLetters`, `DiagramTests.theLicensesAreInTheNotices`,
  the phone app's release-check.sh; simulator captures `names*`.
- rc.R471: Settings › Appearance has "Text" with two values. "System", the default, is the
  system's font everywhere. "Rounded" has Chinese characters in Cuejack Rounded CN, Latin
  letters and digits in the system's font, and the monospaced design (code, chips, labels,
  times) in Menlo with rounded Chinese. A choice acts at once on every open page and is kept
  on this phone (UserDefaults `text-font`); a value this build does not know is System. Every
  `.font(...)` of the app goes through `TextFont`, which gives the font of the view's text
  style, text size and weight (Dynamic Type, Bold Text) with the rounded one first in its cascade
  list; a semibold text has the bold characters, a medium one the regular ones. No line gets
  higher: a row with Chinese is as high as one without. The font files load at the first text that
  needs them, never under System. A character outside the files (GB 2312 from U+3000 on, CJK
  punctuation, full-width forms) is the system's. A heading (rc.R467) does not take the choice, in any font. Left to the system in both: the navigation
  titles, Home's search field, menus, dialogs, the segments of a control, diagrams, and all that the
  widget's process or iOS shows (Live Activity, notifications). Tests: `TextFontTests`,
  `ListTests.testNoTextOfAnAgentIsCut`; simulator captures of `chat-fonts`.
- rc.R472: The font files are Resource Han Rounded CN 0.990 (SIL OFL 1.1), regular and bold, cut
  and renamed by the phone app's chinese-fonts.py: a changed font keeps no name of the
  original. The license is in the app and in THIRD_PARTY_NOTICES.md. Tests:
  `DiagramTests.theLicensesAreInTheNotices`, the phone app's release-check.sh.
- rc.R473: The Chinese font of the headings, for the app and the menu bar's page, is one file:
  Noto Serif SC 2.003 (SIL OFL 1.1) at weight 900, cut and renamed by
  the phone app's chinese-fonts.py, which names the source files and their checksums. It has
  the 8,105 characters of the Table of General Standard Chinese Characters, the Traditional ones
  of Big5 level 1, the CJK punctuation and the full-width forms; no kana and no Hangul. The
  license is in the app and in THIRD_PARTY_NOTICES.md. Tests:
  `DiagramTests.theLicensesAreInTheNotices`, the phone app's release-check.sh.

## Code map

- the phone app's Themes.swift: generated (menubar.R267).
- the phone app's ThemeChoice.swift: `ThemeTrait`, `ThemeChoice`,
  `ThemePicker`, `TextFontPicker`.
- the phone app's TextFont.swift: `TextFont`, the app's `.font(...)`, `StyledText` (a text
  with several fonts or weights).
- the phone app: the rounded fonts and their license.
- the phone app's HomeLinesProbe.swift: `home-lines-names`, a project and a
  session for each kind of name.
- `internal/menubar/web/GrenzeGotisch[wght].ttf`: the headings' font and its license, one copy for the app and
  the menu bar's page (menubar.R283); `CuejackSongSC-Black.ttf` beside it, the same for Chinese.
- the phone app's Theme.swift: `Ink`, `Letters`, `TabTitle`, `NameHeading`, `InkList`, `inkPopover`, `hint`.
- the phone app's CardView.swift: `DarkThemeKey`, `CardColor`.
