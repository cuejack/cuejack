package claude

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// Images of a Claude Code transcript: the base64 image blocks of its rows, a
// user's attached images and a result's.

// imageSource is an image block's source; only base64 sources are read.
type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// rowImage is an image of a row: its ref, media type and size, and its
// base64 data, or the cut of a shrunk row that holds it.
type rowImage struct {
	ref  string
	mime string
	w, h int
	data string
	cut  *jsonl.Cut
}

// imageOf is an image block's image when its source is base64 data of an
// image.
func imageOf(c contentBlock, ref string, cuts []jsonl.Cut) (rowImage, bool) {
	src := c.Source
	if c.Type != "image" || src == nil || src.Type != "base64" || !strings.HasPrefix(src.MediaType, "image/") || src.Data == "" {
		return rowImage{}, false
	}
	im := rowImage{ref: ref, mime: src.MediaType}
	if k, ok := jsonl.CutOf(src.Data, cuts); ok {
		im.cut = &k
		im.w, im.h = harness.Base64Size(string(k.Head))
	} else {
		im.data = src.Data
		im.w, im.h = harness.Base64Size(src.Data)
	}
	return im, true
}

// Image refs are "i<row start>.<block>" for a row's own image and
// "i<row start>.<block>.<part>" for a part of a result's content: the
// place of its block in this transcript.
func imageRef(start int64, block, part int) string {
	ref := "i" + strconv.FormatInt(start, 10) + "." + strconv.Itoa(block)
	if part >= 0 {
		ref += "." + strconv.Itoa(part)
	}
	return ref
}

func refStart(ref string) (int64, bool) {
	a, _, ok := strings.Cut(strings.TrimPrefix(ref, "i"), ".")
	start, err := strconv.ParseInt(a, 10, 64)
	return start, strings.HasPrefix(ref, "i") && ok && err == nil && start >= 0
}

func itemImages(in []rowImage) []harness.ConversationImage {
	if len(in) == 0 {
		return nil
	}
	out := make([]harness.ConversationImage, 0, len(in))
	for _, im := range in {
		out = append(out, harness.ConversationImage{Ref: im.ref, Mime: im.mime, Width: im.w, Height: im.h})
	}
	return out
}

// Image reads an image of the session's transcript: the row at the ref's
// start is read again (shrunk when over jsonl.LineCap) and parsed as for a
// page, and only an image the parse gives under that ref is read.
func (Plugin) Image(_ context.Context, t harness.Target, q harness.ConversationQuery, ref string) (harness.ImageData, bool, error) {
	start, ok := refStart(ref)
	if !ok {
		return harness.ImageData{}, false, nil
	}
	s, why := openSource(t, q)
	if s == nil {
		return harness.ImageData{}, false, errors.New(why)
	}
	defer s.f.Close()
	r := jsonl.New(s.f)
	line, cuts, _, ok := r.RowAt(start)
	if !ok {
		return harness.ImageData{}, false, nil
	}
	for _, b := range parseRow(start, line, cuts) {
		for _, im := range b.images {
			if im.ref != ref {
				continue
			}
			limit := int64(base64.StdEncoding.EncodedLen(harness.MaxImageBytes))
			data := im.data
			if im.cut != nil {
				if data, ok = r.CutBytes(*im.cut, limit); !ok {
					return harness.ImageData{}, false, nil
				}
			} else if int64(len(data)) > limit {
				return harness.ImageData{}, false, nil
			}
			raw, err := base64.StdEncoding.DecodeString(data)
			if err != nil {
				return harness.ImageData{}, false, nil
			}
			return harness.ImageData{Mime: im.mime, Data: raw}, true, nil
		}
	}
	return harness.ImageData{}, false, nil
}
