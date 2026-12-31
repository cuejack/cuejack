package harness

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/gif" // the formats ImageSize reads
	_ "image/jpeg"
	_ "image/png"
)

// ImageHead is how many bytes of an image ImageSize needs, at most: the
// headers of PNG, GIF and of most JPEG files.
const ImageHead = 12 << 10

// ImageSize reads an image's size from its first bytes; 0, 0
// when they do not say it.
func ImageSize(head []byte) (int, int) {
	c, _, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil || c.Width <= 0 || c.Height <= 0 {
		return 0, 0
	}
	return c.Width, c.Height
}

// Base64Size is ImageSize of the image that base64 data (standard
// encoding) holds, from its first bytes only.
func Base64Size(data string) (int, int) {
	n := min(len(data), base64.StdEncoding.EncodedLen(ImageHead)) &^ 3
	head, err := base64.StdEncoding.DecodeString(data[:n])
	if err != nil {
		return 0, 0
	}
	return ImageSize(head)
}
