package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/cuejack/cuejack/internal/harness"
)

// Images of a Codex thread: a user message's data URL and local images, a
// viewed image's path, a generated image (inline, else its saved path), and the
// images of an MCP tool's result and of a dynamic tool's content items.

// itemImage is one image of an item: base64 data, or a local path.
type itemImage struct {
	mime string
	data string
	path string
}

// imagesOf are an item's images, in their order.
func imagesOf(c codexItem) []itemImage {
	var out []itemImage
	switch c.Type {
	case "userMessage":
		for _, p := range c.Content {
			if im, ok := userImage(p.Type, p.URL, p.Path); ok {
				out = append(out, im)
			}
		}
	case "imageView":
		if c.Path != "" {
			out = append(out, itemImage{path: c.Path})
		}
	case "imageGeneration":
		var result string
		if json.Unmarshal(c.Result, &result) == nil && result != "" {
			out = append(out, itemImage{mime: "image/png", data: result})
		} else if c.SavedPath != "" {
			out = append(out, itemImage{path: c.SavedPath})
		}
	case "mcpToolCall":
		var r struct {
			Content []struct {
				Type     string `json:"type"`
				Data     string `json:"data"`
				MimeType string `json:"mimeType"`
			} `json:"content"`
		}
		if json.Unmarshal(c.Result, &r) == nil {
			for _, p := range r.Content {
				if p.Type == "image" && p.Data != "" && strings.HasPrefix(p.MimeType, "image/") {
					out = append(out, itemImage{mime: p.MimeType, data: p.Data})
				}
			}
		}
	case "dynamicToolCall":
		var parts []struct {
			Type     string `json:"type"`
			ImageURL string `json:"imageUrl"`
		}
		if json.Unmarshal(c.ContentItems, &parts) == nil {
			for _, p := range parts {
				if im, ok := dataURL(p.ImageURL); ok && p.Type == "inputImage" {
					out = append(out, im)
				}
			}
		}
	}
	return out
}

// userImage is a user message part's image: a data URL, or a local image's
// path; a remote URL or a file id is none.
func userImage(kind, url, path string) (itemImage, bool) {
	switch {
	case kind == "image":
		return dataURL(url)
	case kind == "localImage" && path != "":
		return itemImage{path: path}, true
	}
	return itemImage{}, false
}

// dataURL is the image of a "data:image/...;base64," URL.
func dataURL(u string) (itemImage, bool) {
	meta, data, ok := strings.Cut(strings.TrimPrefix(u, "data:"), ",")
	mime, base, _ := strings.Cut(meta, ";")
	if !strings.HasPrefix(u, "data:") || !ok || base != "base64" || !strings.HasPrefix(mime, "image/") || data == "" {
		return itemImage{}, false
	}
	return itemImage{mime: mime, data: data}, true
}

// conversationImages are an item's images as the page shows them: a path
// is read for its first bytes only; one that is gone or no image file has
// no type or size, and Image does not read it.
func conversationImages(key string, c codexItem) []harness.ConversationImage {
	var out []harness.ConversationImage
	for i, im := range imagesOf(c) {
		ci := harness.ConversationImage{Ref: key + "." + strconv.Itoa(i), Mime: im.mime}
		if im.path != "" {
			if head, mime, ok := readImageFile(im.path, true); ok {
				ci.Mime = mime
				ci.Width, ci.Height = harness.ImageSize(head)
			}
		} else {
			ci.Width, ci.Height = harness.Base64Size(im.data)
		}
		out = append(out, ci)
	}
	return out
}

// Image refs are an item's id and the image's index among its images.
func parseImageRef(ref string) (string, string, int, bool) {
	i := strings.LastIndexByte(ref, '.')
	if i < 0 {
		return "", "", 0, false
	}
	n, err := strconv.Atoi(ref[i+1:])
	turn, item, ok := parseItemKey(ref[:i])
	return turn, item, n, ok && err == nil && n >= 0
}

// Image reads an image of one of the thread's items: the item is found
// again as Item finds it, and only an image of its own is read.
func (p Plugin) Image(ctx context.Context, t harness.Target, _ harness.ConversationQuery, ref string) (harness.ImageData, bool, error) {
	turn, item, n, ok := parseImageRef(ref)
	if !ok {
		return harness.ImageData{}, false, nil
	}
	s, why := p.openConversation(ctx, t)
	if s == nil {
		return harness.ImageData{}, false, errors.New(why)
	}
	defer s.Close()
	e, ok, err := s.find(ctx, turn, item)
	if err != nil || !ok {
		return harness.ImageData{}, false, err
	}
	images := imagesOf(e.decoded)
	if n >= len(images) {
		return harness.ImageData{}, false, nil
	}
	im := images[n]
	if im.path != "" {
		b, mime, ok := readImageFile(im.path, false)
		return harness.ImageData{Mime: mime, Data: b}, ok, nil
	}
	if len(im.data) > base64.StdEncoding.EncodedLen(harness.MaxImageBytes) {
		return harness.ImageData{}, false, nil
	}
	b, err := base64.StdEncoding.DecodeString(im.data)
	if err != nil {
		return harness.ImageData{}, false, nil
	}
	return harness.ImageData{Mime: im.mime, Data: b}, true, nil
}

// readImageFile reads an image file at an absolute path, at most
// harness.MaxImageBytes, or with head only its first harness.ImageHead
// bytes. The path is opened without blocking (a FIFO never holds the
// open), and only a regular file that holds an image is read.
func readImageFile(path string, head bool) ([]byte, string, bool) {
	if !filepath.IsAbs(path) {
		return nil, "", false
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", false
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > harness.MaxImageBytes || syscall.SetNonblock(fd, false) != nil {
		return nil, "", false
	}
	n := st.Size()
	if head {
		n = min(n, harness.ImageHead)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, "", false
	}
	mime := http.DetectContentType(b)
	return b, mime, strings.HasPrefix(mime, "image/")
}
