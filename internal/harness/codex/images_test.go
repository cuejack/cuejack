package codex

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func imagesShown(it harness.ConversationItem) string {
	var out []string
	for _, im := range it.Images {
		out = append(out, fmt.Sprintf("%s %dx%d", im.Mime, im.Width, im.Height))
	}
	return fmt.Sprint(out)
}

func TestConversationImages(t *testing.T) {
	dir := t.TempDir()
	attached, viewed, made, shot := pngBytes(t, 3, 2), pngBytes(t, 5, 4), pngBytes(t, 7, 6), pngBytes(t, 9, 8)
	local := filepath.Join(dir, "attached.png")
	if err := os.WriteFile(local, attached, 0o644); err != nil {
		t.Fatal(err)
	}
	view := filepath.Join(dir, "viewed.png")
	if err := os.WriteFile(view, viewed, 0o644); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo.png")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-1", "status": "completed"}
		s.status, s.flags = "idle", nil
		s.stored = []map[string]any{
			storedItem("turn-1", map[string]any{"type": "userMessage", "id": "u1", "content": []any{
				map[string]any{"type": "text", "text": "match these"},
				map[string]any{"type": "image", "url": "data:image/png;base64," + b64(attached)},
				map[string]any{"type": "localImage", "path": local},
				map[string]any{"type": "localImage", "path": filepath.Join(dir, "gone.png")},
				map[string]any{"type": "localImage", "path": fifo},
				map[string]any{"type": "image", "url": "https://example.com/x.png"}}}),
			storedItem("turn-1", map[string]any{"type": "imageView", "id": "v1", "path": view}),
			storedItem("turn-1", map[string]any{"type": "imageGeneration", "id": "g1", "status": "completed", "revisedPrompt": "a cat",
				"result": b64(made)}),
			storedItem("turn-1", map[string]any{"type": "mcpToolCall", "id": "m1", "server": "chrome-devtools", "tool": "take_screenshot",
				"status": "completed", "arguments": map[string]any{}, "result": map[string]any{"content": []any{
					map[string]any{"type": "text", "text": "Took a screenshot."},
					map[string]any{"type": "image", "data": b64(shot), "mimeType": "image/png"}}}}),
		}
	})
	tg := target(s.home, "thr-1")
	q := harness.ConversationQuery{Limit: 60}
	p, err := Plugin{}.Tail(context.Background(), tg, q)
	if err != nil || len(p.Items) != 4 {
		t.Fatalf("tail: %v %+v", err, p)
	}
	want := "[user:match these\n[image] tool:view image:" + view + ":completed:false tool:generate image:a cat:completed:false " +
		"tool:chrome-devtools · take_screenshot::completed:false]"
	if got := fmt.Sprint(shown(p.Items)); got != want {
		t.Fatalf("items\n got %s\nwant %s", got, want)
	}
	wantImages := []string{"[image/png 3x2 image/png 3x2  0x0  0x0]", "[image/png 5x4]", "[image/png 7x6]", "[image/png 9x8]"}
	for i, w := range wantImages {
		if got := imagesShown(p.Items[i]); got != w {
			t.Fatalf("item %d images = %s, want %s", i, got, w)
		}
	}
	read := func(ref string) ([]byte, bool) {
		d, ok, err := Plugin{}.Image(context.Background(), tg, q, ref)
		if err != nil {
			t.Fatal(err)
		}
		return d.Data, ok
	}
	for i, want := range [][]byte{attached, viewed, made, shot} {
		if b, ok := read(p.Items[i].Images[0].Ref); !ok || !bytes.Equal(b, want) {
			t.Fatalf("item %d image = %d bytes %v", i, len(b), ok)
		}
	}
	if b, ok := read(p.Items[0].Images[1].Ref); !ok || !bytes.Equal(b, attached) {
		t.Fatalf("the local image = %d bytes %v", len(b), ok)
	}
	for _, i := range []int{2, 3} {
		if _, ok := read(p.Items[0].Images[i].Ref); ok {
			t.Fatalf("image %d (gone, a FIFO) is read", i)
		}
	}
	// The MCP result's output leaves the image's data out.
	d, ok, _ := Plugin{}.Item(context.Background(), tg, q, p.Items[3].ID)
	if !ok || bytes.Contains([]byte(d.Output), []byte(b64(shot)[:20])) {
		t.Fatalf("output = %q", d.Output)
	}
	// Refs: only an image of the item the ref names.
	key := p.Items[1].ID
	for _, ref := range []string{key + ".1", key + ".-1", key, local, itemKey("turn-1", "nope") + ".0", itemKey("turn-2", "v1") + ".0"} {
		if _, ok := read(ref); ok {
			t.Fatalf("ref %q is read", ref)
		}
	}
	other := newAppServer(t, "thr-2")
	other.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-1", "status": "completed"}
		s.stored = []map[string]any{storedItem("turn-1", agentItem("v1", "not an image"))}
	})
	if _, ok, _ := (Plugin{}).Image(context.Background(), target(other.home, "thr-2"), q, key+".0"); ok {
		t.Fatal("another thread reads this thread's ref")
	}
}
