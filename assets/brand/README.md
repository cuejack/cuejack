# Cuejack brand assets

An engraved hand holds a playing card between its middle and index finger; the
card, with the orange star, is in the center. `logo-dark.svg` and
`logo-light.svg` are the masters, drawn elsewhere and put in as they are: edit
no path in them. Every other logo and icon file is made from them.

![Brand preview](preview.png)

## Files and use

| Files | Purpose |
| --- | --- |
| `logo-dark.svg`, `logo-light.svg` | The masters, for a dark and a light ground; matching 1024 px PNGs. Transparent: the page gives the ground. |
| `logo-card.svg`, `logo-card.png` | The card alone, centered; one file for dark and light grounds, since both masters have the same card. Transparent. |
| `app-icon.svg`, `app-icon-card.svg` | The dark master, and the card alone, on the dark tile with continuous rounded-square corners and transparent outer corners. |
| `AppIcon.iconset/`, `AppIcon.icns` | One macOS app icon, dark ground. Ten standard slots: 16, 32, 128, 256 and 512 pt, each at 1x/2x (16–1024 px). |
| `menubar-idle.{svg,pdf,png}`, `menubar-idle@2x.png` | Tilted outline card and solid asterisk. Black on transparent; template image. |
| `menubar-working.{svg,pdf,png}`, `menubar-working@2x.png` | Filled tilted card with a transparent asterisk hole. Black on transparent; template image. |
| `menubar-needs-you.{svg,pdf,png}`, `menubar-needs-you@2x.png` | Filled black card plus gold badge (`#856000`) with white exclamation and rim; light menu bar, non-template. |
| `menubar-needs-you-dark.{svg,pdf,png}`, `menubar-needs-you-dark@2x.png` | White card plus a gold badge (`#f0c674`) with a dark (`#141517`) exclamation and white rim; dark menu bar, non-template. |

Menu PDFs have a transparent **18 × 18 pt** single-page canvas and paths only:
no raster objects or fonts. PNGs are **18 × 18 px** and **36 × 36 px**. In AppKit,
set `NSImage.size = NSSize(width: 18, height: 18)`. Set `isTemplate = true` for
idle/working so macOS supplies the appearance color. Set `isTemplate = false`
for needs-you and choose its normal/dark version using the status item's effective
appearance; refresh it when that appearance changes. The badge is the `needs`
gold, with `on-needs` for its mark, per appearance. Bundle the exact PDFs and
`AppIcon.icns`; no build-time brand libraries are needed
by the application. Plain `@2x` PNG names allow normal AppKit scale pairing.

Only one app icon is supplied. The dark ground preserves the selected design and
works in both system appearances; a separate light app icon is not recommended.
`logo-light.svg` is there for light pages.

## Palette and geometry

| Color | Use |
| --- | --- |
| `#14171c` | Cold ink; the dark ground, and every line of the hand and the card's edge. |
| `#f4f3ef` | Paper; the light ground, and the hand's skin. |
| `#ffffff` | Card face; needs-you rim/exclamation and dark-menu card. |
| `#55595f` | Thin inner card frame. |
| `#e26141` | Signal orange: the stars, on dark and light. |
| `#f0c674`, `#856000` | Needs gold (`needs`, dark and light): the menu badge. |

Template artwork uses pure `#000000`, required for NSImage template use, rather
than cold ink. SVG fills and strokes use exact palette values. Raster edge pixels
mix these values through normal antialiasing; there are no gradients or textures.

The drawing uses a 1254-square viewBox and three groups, back to front:
`hand-back`, `card`, `hand-front`. The masters differ only in the outline of the
hand, a little wider on light. The card leans 12° counterclockwise, as the
menu bar's mark does; its white face is 60% of the canvas high. The stars are
unions of three equal bars.

The icon shows the dark master at its full size, and the wrist runs out over the
tile's edge at the lower right. The card alone keeps its lean, is centered and
its white face is 58% of the canvas high, in the logo and in the icon. Icon
corners follow an n=5 superellipse, with transparent outer corners.

Use the full logo at **128 px or larger**. At **16, 32 and 64 px**, use the card
alone; the hand's engraved lines are too fine at 64 px. Logical icon slots 16/32 pt use
the card at both scales; 128/256/512 pt use the full hand. At 16 px, only the white
card and central orange signal read clearly; small corner indices and the inner
frame are secondary detail. Menu icons are designed for 18 pt, not scaled-down
full logos.

