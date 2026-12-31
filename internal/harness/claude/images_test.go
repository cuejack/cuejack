package claude

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// pngOf is a synthetic PNG of w×h; noisy pixels make it large.
func pngOf(t *testing.T, w, h int, noisy bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(1, 2))
	for y := range h {
		for x := range w {
			c := color.NRGBA{uint8(x), uint8(y), 90, 255}
			if noisy {
				c = color.NRGBA{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256)), 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func imageBlock(data []byte) map[string]any {
	return map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString(data)}}
}

func userBlocks(blocks ...map[string]any) string {
	return row(map[string]any{"type": "user", "timestamp": "2026-10-30T10:00:00Z", "message": map[string]any{"role": "user", "content": blocks}})
}

func resultBlocks(id string, parts ...map[string]any) string {
	return userBlocks(map[string]any{"type": "tool_result", "tool_use_id": id, "content": parts})
}

func readImage(t *testing.T, e *transcriptEnv, ref string) ([]byte, bool) {
	t.Helper()
	d, ok, err := Plugin{}.Image(context.Background(), e.target(e.path), e.query(""), ref)
	if err != nil {
		t.Fatal(err)
	}
	if ok && d.Mime != "image/png" {
		t.Fatalf("mime = %q", d.Mime)
	}
	return d.Data, ok
}

func imagesOf(it harness.ConversationItem) string {
	var out []string
	for _, im := range it.Images {
		out = append(out, fmt.Sprintf("%s %dx%d", im.Mime, im.Width, im.Height))
	}
	return fmt.Sprint(out)
}

func TestTranscriptImages(t *testing.T) {
	e := newTranscriptEnv(t)
	shot, photo := pngOf(t, 40, 30, false), pngOf(t, 8, 6, false)
	e.write(t,
		userBlocks(map[string]any{"type": "text", "text": "Use these colors"}, imageBlock(photo)),
		userBlocks(imageBlock(photo)),
		agentRow(callBlock("toolu_shot", "mcp__chrome-devtools__take_screenshot", "")),
		resultBlocks("toolu_shot", map[string]any{"type": "text", "text": "Took a screenshot."}, imageBlock(shot)),
		userBlocks(map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "https://example.com/a.png"}}),
	)
	p := tailRead(t, e)
	if got := fmt.Sprint(texts(p.Items)); got != `[user:Use these colors user: tool:chrome-devtools · take_screenshot:{"command":""}:completed user:[image]]` {
		t.Fatalf("items = %v", got)
	}
	want := []string{"[image/png 8x6]", "[image/png 8x6]", "[image/png 40x30]", "[]"}
	for i, w := range want {
		if got := imagesOf(p.Items[i]); got != w {
			t.Fatalf("item %d images = %s, want %s", i, got, w)
		}
	}
	if b, ok := readImage(t, e, p.Items[2].Images[0].Ref); !ok || !bytes.Equal(b, shot) {
		t.Fatalf("the screenshot = %d bytes, %v", len(b), ok)
	}
	if b, ok := readImage(t, e, p.Items[0].Images[0].Ref); !ok || !bytes.Equal(b, photo) {
		t.Fatalf("the attached image = %d bytes, %v", len(b), ok)
	}
	d, ok, _ := Plugin{}.Item(context.Background(), e.target(e.path), e.query(""), p.Items[2].ID)
	if !ok || d.Output != "Took a screenshot." {
		t.Fatalf("the tool's output = %q", d.Output)
	}
	// A live read of a result whose call it shows carries the images.
	e.append(t, agentRow(callBlock("toolu_two", "Bash", "shot")))
	p = liveRead(t, e, p.After)
	e.append(t, resultBlocks("toolu_two", imageBlock(shot), imageBlock(photo)))
	p = liveRead(t, e, p.After)
	if len(p.Items) != 1 || imagesOf(p.Items[0]) != "[image/png 40x30 image/png 8x6]" {
		t.Fatalf("live = %v %v", texts(p.Items), p.Items)
	}
}

func TestTranscriptImageInALongRow(t *testing.T) {
	e := newTranscriptEnv(t)
	big := pngOf(t, 700, 700, true)
	if base64.StdEncoding.EncodedLen(len(big)) <= jsonl.LineCap {
		t.Fatalf("the image is not over jsonl.LineCap: %d", len(big))
	}
	e.write(t, userRow("before"), agentRow(callBlock("toolu_big", "Read", "shot.png")),
		resultBlocks("toolu_big", map[string]any{"type": "text", "text": "A \"quoted\" note\\"}, imageBlock(big)), userRow("after"))
	p := tailRead(t, e)
	if got := fmt.Sprint(texts(p.Items)); got != "[user:before tool:Read:shot.png:completed user:after]" {
		t.Fatalf("items = %v", got)
	}
	if got := imagesOf(p.Items[1]); got != "[image/png 700x700]" {
		t.Fatalf("images = %s", got)
	}
	if b, ok := readImage(t, e, p.Items[1].Images[0].Ref); !ok || !bytes.Equal(b, big) {
		t.Fatalf("the long row's image = %d bytes, %v", len(b), ok)
	}
	d, ok, _ := Plugin{}.Item(context.Background(), e.target(e.path), e.query(""), p.Items[1].ID)
	if !ok || d.Output != "A \"quoted\" note\\" {
		t.Fatalf("the long row's output = %q %v", d.Output, ok)
	}
}

// Image reads only a ref of the session's own items: another session's
// ref, a ref of a row without that image and a path are not found.
func TestTranscriptImageRefsAreScoped(t *testing.T) {
	a, b := newTranscriptEnv(t), newTranscriptEnv(t)
	img := pngOf(t, 4, 4, false)
	a.write(t, userBlocks(map[string]any{"type": "text", "text": "mine"}, imageBlock(img)))
	b.write(t, userRow("a row of another session, longer than the first one"), userBlocks(imageBlock(img)))
	ref := tailRead(t, a).Items[0].Images[0].Ref
	if _, ok := readImage(t, a, ref); !ok {
		t.Fatal("the session's own ref is not read")
	}
	for _, crafted := range []string{"i0.1", "i0.0", "i1.1", "i0.1.0", "/etc/passwd", "i-5.1", ""} {
		if _, ok := readImage(t, a, crafted); ok && crafted != ref {
			t.Fatalf("ref %q is read", crafted)
		}
	}
	if _, ok := readImage(t, b, ref); ok {
		t.Fatalf("session b reads session a's ref %q", ref)
	}
	// A hidden row's image is none of the session's items.
	a.write(t, row(map[string]any{"type": "user", "isSidechain": true, "message": map[string]any{"role": "user", "content": []any{imageBlock(img)}}}))
	if _, ok := readImage(t, a, "i0.0"); ok {
		t.Fatal("a sidechain row's image is read")
	}
}
