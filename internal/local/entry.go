package local

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/cuejack/cuejack/internal/service"
)

// selfResolving are the routes that are identity entries themselves: each
// resolves the session key it is given, so the socket entry does not check
// it.
var selfResolving = map[string]string{
	"POST " + relayPath: "the MCP relay: its explicit mode is checked at each call (mcp.Checked)",
	"POST /v1/waiters":  "a waiter's registration: it creates the session's record, or links it",
	"POST /v1/prompts":  "a prompt hook's open: it resolves its session key and answers the role",
	"POST " + filesPath: "a file upload: it names no originator; the request that names its token is checked",
}

// originatorKeys are the request keys that name an originator: the
// caller's, and the route the owner gives a schedule. Other keys name
// roster handles, which only a registered session has.
var originatorKeys = []string{"originator", "route"}

// checkedEntry is a socket's request entry: before a route that can write
// runs, every originator the request names passes service.CheckCaller.
type checkedEntry struct {
	svc *service.Service
	mux *http.ServeMux
}

func (e checkedEntry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, pattern := e.mux.Handler(r); r.Method != http.MethodGet && selfResolving[pattern] == "" {
		names, body, err := callers(r)
		if err != nil {
			respond(w, r, nil, err)
			return
		}
		if body != nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		}
		for _, who := range names {
			if err := e.svc.CheckCaller(r.Context(), who); err != nil {
				respond(w, r, nil, err)
				return
			}
		}
	}
	e.mux.ServeHTTP(w, r)
}

// callers gives every originator a request names, and the body it read
// for the route: each value of an identity key in the query, and each
// string value of an identity key among the members of a JSON object
// body, every occurrence, not only the last. The route's encoding/json
// struct decode leaves a string field equal to one of those occurrences
// (a later null keeps the earlier string, a value of another type fails
// the decode), so when each one is checked, a route never acts on a name
// the entry did not check. A body that is not a JSON object names none:
// its route refuses it.
func callers(r *http.Request) ([]string, []byte, error) {
	var names []string
	for key, values := range r.URL.Query() {
		if namesOriginator(key) {
			names = append(names, values...)
		}
	}
	if r.Body == nil || r.Body == http.NoBody {
		return names, nil, nil
	}
	// The route reads at most 1 MiB; a longer body is left whole for its
	// own refusal.
	body, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024+1))
	if err != nil {
		return nil, nil, invalid("request body could not be read")
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return names, body, nil
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			break
		}
		key, _ := t.(string)
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			break
		}
		var who string
		if namesOriginator(key) && json.Unmarshal(value, &who) == nil && string(value) != "null" {
			names = append(names, who)
		}
	}
	return names, body, nil
}

// namesOriginator reports whether a request key names an originator, in
// any spelling the routes' JSON decoder matches.
func namesOriginator(key string) bool {
	for _, k := range originatorKeys {
		if strings.EqualFold(key, k) {
			return true
		}
	}
	return false
}
