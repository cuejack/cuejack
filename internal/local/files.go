package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/service"
)

// filesPath is the agent socket's upload route: one file's bytes, read by
// a caller-side reader, answered with its token.
const filesPath = "/v1/files"

// FileNameHeader carries an upload's file name, query-escaped.
const FileNameHeader = "Cuejack-File-Name"

// Upload sends one file's bytes to the daemon and returns its token.
func (c *Client) Upload(ctx context.Context, name string, data []byte) (service.Upload, error) {
	var out service.Upload
	req, err := http.NewRequestWithContext(ctx, "POST", "http://cuejack"+filesPath, bytes.NewReader(data))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(FileNameHeader, url.QueryEscape(name))
	resp, err := c.http.Do(req)
	if err != nil {
		return out, c.transportError(err)
	}
	defer resp.Body.Close()
	// The reply is one complete JSON document within its bound: a cut,
	// a second document or a reply without a token is no upload.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUploadReply+1))
	if err != nil {
		return out, c.transportError(err)
	}
	if resp.StatusCode != http.StatusOK {
		var e service.Error
		if len(body) > maxUploadReply || oneDocument(body, &e) != nil || e.Code == "" {
			return out, fmt.Errorf("daemon returned HTTP %d", resp.StatusCode)
		}
		return out, &e
	}
	if len(body) > maxUploadReply || oneDocument(body, &out) != nil ||
		!strings.HasPrefix(out.Token, service.UploadPrefix) || len(out.Token) == len(service.UploadPrefix) {
		return service.Upload{}, errors.New("the daemon's upload reply is not one valid token")
	}
	return out, nil
}

// maxUploadReply bounds an upload's reply: a token and one file's
// descriptor, or an error.
const maxUploadReply = 64 << 10

func oneDocument(body []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(body))
	if err := d.Decode(v); err != nil {
		return err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return service.ErrNotOneDocument
	}
	return nil
}

// UploadFiles reads paths as the caller (files.ReadLocal) and uploads each
// file, in order: the tokens a request names its files by. Every error
// says that nothing was sent.
func (c *Client) UploadFiles(ctx context.Context, paths []string) ([]string, error) {
	local, err := files.ReadLocal(paths)
	if err != nil {
		return nil, err
	}
	tokens := make([]string, len(local))
	for i, l := range local {
		u, err := c.Upload(ctx, l.Name, l.Data)
		if err != nil {
			var se *service.Error
			if errors.As(err, &se) {
				return nil, se
			}
			return nil, fmt.Errorf("file %s was not stored: %w. Nothing was sent", l.Name, err)
		}
		tokens[i] = u.Token
	}
	return tokens, nil
}
