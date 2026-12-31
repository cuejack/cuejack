package service

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // decoded for scaling
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Images of a conversation: an item's images are refs of its plugin;
// ConversationImage reads one, scaled to fit.

// Image bounds.
const (
	convImages   = 8
	convRefLimit = 512
	// MaxImageEdge bounds the longest edge a caller asks for.
	MaxImageEdge = 4096
	// maxImagePixels bounds the images decoded for scaling.
	maxImagePixels = 32 << 20
)

// jpegQualities are tried in order until the image fits.
var jpegQualities = []int{85, 75, 65, 50, 35}

// ConversationImage is one image of an item: the plugin's ref, the media
// type and the image's own size in pixels (0 when not known).
type ConversationImage struct {
	Ref    string `json:"ref"`
	Mime   string `json:"mime,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ConversationImageRequest reads image Ref of the session Handle with its
// longest edge at most Longest pixels, encoded in at most MaxBytes.
type ConversationImageRequest struct {
	Handle   string
	Ref      string
	Longest  int
	MaxBytes int
}

// ConversationImageData is an image as sent: its type, size and bytes, or
// TooLarge when no version of it at that edge fits.
type ConversationImageData struct {
	Ref      string `json:"ref"`
	Mime     string `json:"mime,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Data     []byte `json:"data,omitempty"`
	TooLarge bool   `json:"tooLarge,omitempty"`
}

// boundImages keeps an item's first 8 images, each with a ref of at most
// 512 bytes.
func boundImages(in []harness.ConversationImage) []ConversationImage {
	var out []ConversationImage
	for _, im := range in {
		if len(out) == convImages {
			break
		}
		if im.Ref == "" || len(im.Ref) > convRefLimit {
			continue
		}
		mime := im.Mime
		if !strings.HasPrefix(mime, "image/") || len(mime) > 64 {
			mime = ""
		}
		out = append(out, ConversationImage{Ref: im.Ref, Mime: mime, Width: max(im.Width, 0), Height: max(im.Height, 0)})
	}
	return out
}

// ConversationImage reads an image of a session's conversation for the
// owner, from the session's plugin, scaled to fit.
func (s *Service) ConversationImage(ctx context.Context, role Role, in ConversationImageRequest) (ConversationImageData, error) {
	if err := require(role, Owner, "reading a conversation"); err != nil {
		return ConversationImageData{}, err
	}
	if in.Ref == "" || len(in.Ref) > convRefLimit || in.Longest <= 0 || in.Longest > MaxImageEdge || in.MaxBytes <= 0 {
		return ConversationImageData{}, fail(InvalidArgument, "give a ref and a size")
	}
	a, err := s.store.AgentByHandle(ctx, in.Handle)
	if err != nil {
		return ConversationImageData{}, translate(err, conversationMessages)
	}
	gone := fail(NotFound, "This image is not on the Mac now.")
	if a.Kind != task.KindSession {
		return ConversationImageData{}, gone
	}
	if strings.HasPrefix(in.Ref, inputImageRef) {
		d, ok, err := s.inputImage(ctx, a, in.Ref)
		if err != nil {
			return ConversationImageData{}, err
		}
		if !ok {
			return ConversationImageData{}, gone
		}
		out := fitImage(d, in.Longest, in.MaxBytes)
		out.Ref = in.Ref
		return out, nil
	}
	src, ok := s.conversationSource(a)
	images, ok2 := src.(harness.ConversationImages)
	if !ok || !ok2 {
		return ConversationImageData{}, gone
	}
	t, err := s.sourceTarget(ctx, a.Handle)
	if err != nil {
		return ConversationImageData{}, translate(err, conversationMessages)
	}
	d, ok, err := images.Image(ctx, t, sourceQuery(s, ""), in.Ref)
	if err != nil {
		return ConversationImageData{}, sourceError(err)
	}
	if !ok || len(d.Data) == 0 {
		return ConversationImageData{}, gone
	}
	out := fitImage(d, in.Longest, in.MaxBytes)
	out.Ref = in.Ref
	return out, nil
}

// fitImage scales an image to longest and encodes it within maxBytes: the
// original when it fits both; else an area average, PNG when it has
// alpha and fits, else JPEG at the first quality that fits. An image the
// standard library cannot decode is sent as it is when it fits.
func fitImage(d harness.ImageData, longest, maxBytes int) ConversationImageData {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(d.Data))
	if err != nil {
		if len(d.Data) <= maxBytes && strings.HasPrefix(d.Mime, "image/") {
			return ConversationImageData{Mime: d.Mime, Data: d.Data}
		}
		return ConversationImageData{TooLarge: true}
	}
	if max(cfg.Width, cfg.Height) <= longest && len(d.Data) <= maxBytes {
		return ConversationImageData{Mime: "image/" + format, Width: cfg.Width, Height: cfg.Height, Data: d.Data}
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxImagePixels {
		return ConversationImageData{TooLarge: true}
	}
	img, _, err := image.Decode(bytes.NewReader(d.Data))
	if err != nil {
		return ConversationImageData{TooLarge: true}
	}
	small := scale(img, longest)
	w, h := small.Bounds().Dx(), small.Bounds().Dy()
	alpha := format != "jpeg" && hasAlpha(small)
	var b bytes.Buffer
	if alpha {
		if png.Encode(&b, small) == nil && b.Len() <= maxBytes {
			return ConversationImageData{Mime: "image/png", Width: w, Height: h, Data: b.Bytes()}
		}
		small = onWhite(small)
	}
	for _, q := range jpegQualities {
		b.Reset()
		if jpeg.Encode(&b, small, &jpeg.Options{Quality: q}) == nil && b.Len() <= maxBytes {
			return ConversationImageData{Mime: "image/jpeg", Width: w, Height: h, Data: b.Bytes()}
		}
	}
	return ConversationImageData{TooLarge: true}
}

// scale is img with its longest edge at most longest pixels, by the
// average of the source pixels each one covers (premultiplied).
func scale(img image.Image, longest int) *image.RGBA {
	sb := img.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	src := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(src, src.Bounds(), img, sb.Min, draw.Src)
	dw, dh := sw, sh
	if m := max(sw, sh); m > longest {
		dw, dh = max(sw*longest/m, 1), max(sh*longest/m, 1)
	}
	if dw == sw && dh == sh {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// xs[i] is where destination column i starts in the source.
	xs := make([]int, dw+1)
	for i := range xs {
		xs[i] = i * sw / dw
	}
	sums := make([]uint64, 4*dw)
	for y := range dh {
		y0, y1 := y*sh/dh, max((y+1)*sh/dh, y*sh/dh+1)
		clear(sums)
		for sy := y0; sy < y1; sy++ {
			row := src.Pix[sy*src.Stride:]
			for x := range dw {
				for sx := xs[x]; sx < max(xs[x+1], xs[x]+1); sx++ {
					p := row[4*sx : 4*sx+4]
					s := sums[4*x : 4*x+4]
					s[0] += uint64(p[0])
					s[1] += uint64(p[1])
					s[2] += uint64(p[2])
					s[3] += uint64(p[3])
				}
			}
		}
		out := dst.Pix[y*dst.Stride:]
		for x := range dw {
			n := uint64((y1 - y0) * max(xs[x+1]-xs[x], 1))
			for c := range 4 {
				out[4*x+c] = uint8((sums[4*x+c] + n/2) / n)
			}
		}
	}
	return dst
}

func hasAlpha(img *image.RGBA) bool {
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0xff {
			return true
		}
	}
	return false
}

// onWhite is img over a white ground, for JPEG.
func onWhite(img *image.RGBA) *image.RGBA {
	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(out, out.Bounds(), img, img.Bounds().Min, draw.Over)
	return out
}
