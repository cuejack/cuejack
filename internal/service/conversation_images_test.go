package service

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// imgFake is convFake with images, by ref.
type imgFake struct {
	convFake
	images map[string]harness.ImageData
}

func (f imgFake) Image(_ context.Context, _ harness.Target, _ harness.ConversationQuery, ref string) (harness.ImageData, bool, error) {
	d, ok := f.images[ref]
	return d, ok, nil
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// picture is a w×h opaque image: a gradient, or noise.
func picture(w, h int, noisy bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(3, 4))
	for y := range h {
		for x := range w {
			c := color.NRGBA{uint8(x * 255 / w), uint8(y * 255 / h), 120, 255}
			if noisy {
				c = color.NRGBA{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256)), 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func decoded(t *testing.T, d ConversationImageData) image.Image {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(d.Data))
	if err != nil || "image/"+format != d.Mime || img.Bounds().Dx() != d.Width || img.Bounds().Dy() != d.Height {
		t.Fatalf("decoded %s %v %v, answer %s %dx%d", format, err, img.Bounds(), d.Mime, d.Width, d.Height)
	}
	return img
}

func TestFitImage(t *testing.T) {
	t.Parallel()
	small := encodePNG(t, picture(40, 30, false))
	if d := fitImage(harness.ImageData{Mime: "image/png", Data: small}, 512, 1<<20); !bytes.Equal(d.Data, small) || d.Width != 40 || d.Mime != "image/png" {
		t.Fatalf("a small image = %s %dx%d", d.Mime, d.Width, d.Height)
	}
	shot := encodePNG(t, picture(3000, 2000, false))
	d := fitImage(harness.ImageData{Mime: "image/png", Data: shot}, 2048, 786<<10)
	if d.TooLarge || d.Mime != "image/jpeg" || d.Width != 2048 || d.Height != 1365 || len(d.Data) > 786<<10 {
		t.Fatalf("a large screenshot = %s %dx%d %d bytes", d.Mime, d.Width, d.Height, len(d.Data))
	}
	decoded(t, d)
	// Noise needs a lower quality to fit, and does not fit a tiny bound.
	noise := encodePNG(t, picture(1200, 1200, true))
	d = fitImage(harness.ImageData{Mime: "image/png", Data: noise}, 512, 100<<10)
	if d.TooLarge || d.Mime != "image/jpeg" || len(d.Data) > 100<<10 {
		t.Fatalf("noise = %v %s %d bytes", d.TooLarge, d.Mime, len(d.Data))
	}
	var best bytes.Buffer
	_ = jpeg.Encode(&best, decoded(t, d), &jpeg.Options{Quality: jpegQualities[0]})
	if best.Len() <= 100<<10 {
		t.Fatal("the first quality would have fit: the test does not lower it")
	}
	if d := fitImage(harness.ImageData{Mime: "image/png", Data: noise}, 512, 4<<10); !d.TooLarge || d.Data != nil {
		t.Fatalf("a bound nothing fits = %+v", d.Mime)
	}
	// Alpha stays PNG; the average is premultiplied.
	clear := image.NewNRGBA(image.Rect(0, 0, 1000, 500))
	for y := range 500 {
		for x := range 500 {
			clear.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 255})
		}
	}
	d = fitImage(harness.ImageData{Mime: "image/png", Data: encodePNG(t, clear)}, 2, 1<<20)
	img := decoded(t, d)
	if d.Mime != "image/png" || d.Width != 2 || d.Height != 1 {
		t.Fatalf("alpha = %s %dx%d", d.Mime, d.Width, d.Height)
	}
	if l, r := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA), color.NRGBAModel.Convert(img.At(1, 0)).(color.NRGBA); l.A != 255 || l.R != 255 || r.A != 0 {
		t.Fatalf("alpha pixels = %v %v", l, r)
	}
	// What the standard library cannot decode goes as it is, when it fits.
	webp := []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")
	if d := fitImage(harness.ImageData{Mime: "image/webp", Data: webp}, 512, 1<<20); !bytes.Equal(d.Data, webp) || d.Mime != "image/webp" {
		t.Fatalf("webp = %+v", d)
	}
	if d := fitImage(harness.ImageData{Mime: "image/webp", Data: webp}, 512, 4); !d.TooLarge {
		t.Fatal("a large webp is sent")
	}
}

func TestConversationImages(t *testing.T) {
	t.Parallel()
	f := imgFake{convFake: convFake{src: &convSource{}}, images: map[string]harness.ImageData{
		"r1": {Mime: "image/png", Data: encodePNG(t, picture(1000, 400, false))}}}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "w1", Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	list, _, _ := store.Agents(ctx, false)
	handle := ""
	for _, a := range list {
		if a.Originator == "conv:s1" {
			handle = a.Handle
		}
	}
	images := []harness.ConversationImage{{Ref: strings.Repeat("x", 513)}, {Ref: "r1", Mime: "image/png", Width: 1000, Height: 400}}
	for range 9 {
		images = append(images, harness.ConversationImage{Ref: "r2", Mime: "text/html"})
	}
	f.add(harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "shot"}, Images: images})
	c := readConv(t, svc, ConversationRequest{Handle: handle})
	got := c.Items[0].Images
	if len(got) != 8 || got[0] != (ConversationImage{Ref: "r1", Mime: "image/png", Width: 1000, Height: 400}) || got[1].Mime != "" {
		t.Fatalf("images = %+v", got)
	}
	read := func(role Role, handle, ref string, edge int) (ConversationImageData, error) {
		return svc.ConversationImage(ctx, role, ConversationImageRequest{Handle: handle, Ref: ref, Longest: edge, MaxBytes: 786 << 10})
	}
	d, err := read(Owner, handle, "r1", 512)
	if err != nil || d.Ref != "r1" || d.Width != 512 || d.Height != 204 || d.Mime != "image/jpeg" {
		t.Fatalf("thumb = %v %s %dx%d", err, d.Mime, d.Width, d.Height)
	}
	if _, err := read(Agent, handle, "r1", 512); CodeOf(err) != PermissionDenied {
		t.Fatalf("an agent reads an image: %v", err)
	}
	if _, err := read(Owner, handle, "r2", 512); CodeOf(err) != NotFound {
		t.Fatalf("a ref the plugin does not give: %v", err)
	}
	if _, err := read(Owner, handle, "r1", MaxImageEdge+1); CodeOf(err) != InvalidArgument {
		t.Fatalf("a large edge: %v", err)
	}
	if _, err := read(Owner, "nobody", "r1", 512); CodeOf(err) != NotFound {
		t.Fatalf("no agent: %v", err)
	}
}
