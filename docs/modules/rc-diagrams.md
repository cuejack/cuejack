# Remote Control: diagrams

## Purpose

How the iOS app draws a `mermaid` code block of an agent's text
(rc-agent-text.md): mermaid 13 (decision 2026-12-24, "Mermaid draws the
phone's diagrams") in a worker of one hidden page, once, to a picture.
Part of the rc module; nothing here reaches the Mac.

## Rules

- rc.R459: The page that draws (`DiagramPage`). One hidden WKWebView for all
  drawings; no script of a document runs in it, and it keeps nothing on disk. Its
  policy allows `data:` images and a worker from the app's own text, and no
  other load. Mermaid runs in that worker, started from the page's own script
  world: there the policy holds for the worker too, and in the app's world
  (`.defaultClient`) it does not. An SVG comes into a page only as the source of
  an image, in which no script runs and nothing loads, and leaves it as a PDF
  (`createPDF`): the thread's picture and the large view are drawn from that PDF,
  and no second page ever has the SVG. Bounds: a source of 20,000 bytes, 300 nodes, 300 edges, 1 MB of
  SVG, 3 s for a drawing. A drawing with a picture in it (`@{ img: … }`) is
  refused. The page has the library once, at one address for all its workers. A worker that is late is ended, and the page stays: WebKit
  lets an endless script of a page run on for as long as the app lives. The page
  goes 20 s after the last drawing and with a memory warning. Tests:
  `DiagramTests.aHostileSourceReachesNothing` (with a listener and a control),
  `DiagramTests.anEndlessScriptEnds`, `DiagramTests.whatIsNotADrawingIsRefused`,
  `DiagramTests.anIdlePageGoes`, `DiagramTests.theLibraryIsThereOnce`,
  `DiagramTests.aDrawingReadsNoFile`, `DiagramTests.aDrawingHasNoLinks`,
  `DiagramTests.aSourceDoesNotReachTheNextDrawing`, `DiagramTests.aSizeThatCannotBeIsRefused`, `DiagramTests.aPictureIsWhole`,
  `DiagramTests.aDrawingIsLinesAndLetters` (AppModelTests, in macOS's WebKit).
- rc.R460: In the thread (`DiagramBlock`, `Diagrams`). A closed block stands
  where a code block does (rc.R450): a band of the bubble, or a box in a list or a quote, as a picture on the page's
  surface, never wider than the column nor larger than it was laid out, at most
  560 pt high. Until the block is closed, until the picture is there and whenever
  there is none (a refused source, a type that is not in the bundle, a bound, no
  answer) the source shows as a code block, without a word about it. So the height changes once,
  and the page does not jump: the end stays at the end, and what is read further
  up stays in place. The page keeps that place (rc.R109) only at
  rest, so an answer that comes during a flick shows when the scroll ends, and one that
  shows is a cause for the end's requests (rc.R150). The thread has all its rows, so each has its drawing
  made when the page opens, the newest first, and keeps its size and its type; the picture
  comes when the row is in view and goes when it is not. Drawings are made one at a time and
  kept by source, theme, surface, width and text size, up to 48 MB with their PDFs, the last used
  last to go; the sizes of 500 stay longer. A row in view without its picture is empty at its
  height, not the source, which would change the height twice. A refused source is
  not asked again, one without an answer once more; what fails while the app is
  behind does not count. VoiceOver: "Diagram", the type, the source as the value, and the
  action "Copy source". Tests: `DiagramTests.drawingsAreKeptWithinABound`,
  `DiagramTests.aRefusedSourceIsAskedOnceAndASlowOneTwice` (AppModelTests),
  `MarkdownTests.aClosedMermaidBlockIsADrawing`,
  `DiagramTests.testScrollingBackChangesNoHeight`,
  `DiagramTests.testALateDrawingWaitsForTheScrollsEnd`,
  `DiagramTests.testAReplyWithADrawingMovesNothing`.
- rc.R461: Large (`DiagramViewer`). A tap opens the drawing over the page, from its
  PDF in tiles, so it is sharp at every zoom. One narrower than the screen
  opens at its own size and scrolls, a wider one whole. Pinch and pan, up to 6
  times its own size; a double tap goes in and back. "Copy source"; × or a pull
  down while it is whole closes, as in the image viewer (rc.R111). It covers the
  page: no request below it counts as seen (rc.R377). Tests:
  `DiagramTests.testATapOpensItLarge`,
  `DiagramTests.testNothingUnderTheLargeViewCountsAsSeen`.
- rc.R462: The bundle and the look (the phone app). One command makes
  `diagram.js` from `look.js` and the packages that `package-lock.json` pins with
  their digests: no install script runs, the bundle is made twice and must be the same bytes, and
  `bundle.sha256` records what went in and what came out. The same command
  writes the license texts of these packages to `mermaid-licenses.txt`, which goes into the app
  beside the bundle; `release-check.sh` looks for it in the built app. No screen shows it yet. Eleven types:
  flowchart, sequence, state, class, ER, pie, bar and line (xychart), Gantt, mind
  map, timeline, Git graph. The start and the ends are green,
  a choice yellow, a store purple, a step blue; each participant of a sequence
  has a color, and a message its sender's. In a drawing the colors are
  content, no state and no request. They stand on the theme's surface and
  text colors. A source cannot change the theme, the fonts or the layout engine;
  a color that it gives a node stays. A Gantt chart keeps only the dates that
  say something new and have room. Letters are 14 pt and follow the text size up
  to twice that. Tests: `DiagramTests.theBundleIsTheRecordedOne`,
  `DiagramTests.theLicensesAreInTheNotices`,
  `DiagramTests.everyTypeIsDrawn`, `DiagramTests.theLookSaysWhatANodeIs`,
  `DiagramTests.aGanttsDatesHaveRoom` (AppModelTests).

## Code map

- the phone app: `look.js` (the worker), the pinned packages, `build.sh`.
- the phone app's DiagramPage.swift: the page, one drawing.
- the phone app's Diagrams.swift: what is kept, the order, the types' words.
- the phone app's DiagramBlock.swift: the thread's picture and the large view, on `ZoomScroll.swift`.
- the phone app's DiagramProbe.swift and
  `UITests/DiagramTests.swift`: the UI tests.

An update of mermaid: change the versions in `package.json`, run `npm install
--package-lock-only --ignore-scripts` there, build the bundle, then look at the
pictures: the look uses mermaid's names of its CSS
variables, groups and model.
