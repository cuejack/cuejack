# Remote Control: images in a conversation

## Purpose

How a conversation's images reach the phone and show there: the call
`conversation.image` and its bytes bound, the tiles in the thread, the
viewer, the load states and the phone's cache. Part of the rc module's
conversations; its purpose, other rules and code map are in
rc-conversation.md.

## Rules

- rc.R111: Images (decision 2026-10-30). A conversation item carries `images`
  (service.R78). `conversation.image` with `handle`, `ref` and `size` (`thumb`
  512,
  `large` 1024 or `full` 2048 px, the longest edge) reads one through
  `rc.Owner`'s `ConversationImage` with the bytes bound that keeps the
  answer (`ref`, `mime`, `width`, `height`, base64 `data`, or
  `tooLarge`) within one relay message: (1 MiB − 1 KiB) × 3/4. The pictures
  of a message from the phone show in the same way (rc.R435). The app: a user's attached
  images sit above the bubble, longest edge 150 pt, in a row that
  scrolls when it is wider than the column; an agent's below it
  and an open step's below its line, one per row or two side by side; a
  folded steps row shows its images at 28 × 20 at its right (rc.R474). Each box has the image's shape from `width` and `height` (4:3
  when unknown) before the bytes arrive, so nothing moves. A tap opens
  the viewer: black, pinch and double-tap zoom, a swipe between the
  images of one item or row, also those behind "+N" ("1 / 2"), a swipe down
  or × closes. The system's scroll view zooms (1x to 5x, about the fingers) and pans
  each picture; a double tap goes to 2.5x at its place, or back. At 1x a mostly
  vertical drag down by one finger closes, and a touch with a second finger never
  does; every other drag turns the page. Zoomed no drag turns the page, also at
  the picture's edge, and the last finger of a pinch moves nothing. A picture that
  comes late changes neither zoom nor place; a page that one leaves, and a
  screen that turns, go to 1x. The picture in front and the one on each side are
  read, no other. The
  caption is the source (the tool's name, "Your image") and the age, and
  the size shown. The viewer reads `full`, and `large` when `full` is too
  large. States: "Image too large" (nothing fits), "Not on the Mac now"
  (404), "Tap to load" (no connection or no answer; a tap, a new
  connection or the next read after a failed one loads it). A read held
  on a replaced connection is read again on the new one; the old answer
  is dropped. A decoded image is kept by machine, session, ref, size and
  a digest of its bytes. Fetched
  images are kept in the phone's cache (at most 64 MiB per machine, the
  oldest dropped, deleted with the machine). Tests:
  `TestChannelReadsAnImage`,
  `ConversationImagesTests.itemsDecodeTheirImages`; CuejackKit
  `ConversationImagesTests`; AppModel `ImageModelTests`; `ViewerTests` and
  `ViewerZoomTests`; captures 5-chat and
  16-image-viewer.
- rc.R474: One layout gives a folded steps row's words and images their places, so
  nothing lies over another at any width, text size or count. The words come first:
  the images go from three to two to one, then "+N" for the rest, before the label
  ends with "…". At least one image stays, and the failure is never cut. At the
  accessibility sizes the words wrap over the whole width and the images have the line
  under them. An image takes a tap over the row's 44 pt height, less the up to
  10 pt that a one-line row next to it takes as every such row does, and opens the
  viewer at itself, and "+N" (over 44 pt too; "5 more images" for VoiceOver) at the
  first image that is not shown; the words and the free room open the steps. An opened step keeps
  the height of its lines, so they do not lie over the next row. Tests:
  `StepsTests`, `ViewerTests`.

## Code map

- `internal/rc/channel.go`: `conversation.read`, `conversation.item`,
  `conversation.image` (rc.R111), `agent.stop` and the conversation stream; `internal/rc/rc.go`: the
  machine list in the status view.
- `internal/rc/owner.go`: `Conversation`, `ConversationItem` and
  `ConversationImage` on `rc.Owner`.
- the phone app's ConversationImages.swift: the image tiles and the
  viewer, whose `PictureScroll` decides whose a drag is (rc.R111), on `ZoomScroll.swift`, the zoom it shares with the large drawing (rc.R461); `ConversationModel.loadImage` their states.
- the phone app's StepsProbe.swift: the rows of `StepsTests` (rc.R474).
