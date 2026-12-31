package local

import (
	"net/http"
	"net/url"
	"strings"

	ownerrelay "github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// IngressBase is the public base URL of the Mac's ingress at the relay
// of relayURL.
func IngressBase(relayURL string, key *ownerrelay.MacKey) string {
	u, err := url.Parse(relayURL)
	if err != nil {
		return ""
	}
	scheme := "https"
	if u.Scheme == "ws" {
		scheme = "http"
	}
	return scheme + "://" + u.Host + strings.TrimSuffix(u.Path, "/") + "/o/" + connector.IngressID(key)
}

// cloudIngress is the daemon's ingress at the relay setting's relay: nil
// while the cloudIngress setting is off or the composition root gives no
// handler.
func cloudIngress(s task.Settings, svc *service.Service, options Options, key *ownerrelay.MacKey) (in *connector.Ingress, base string) {
	if !s.CloudIngress || options.Ingress == nil {
		return nil, ""
	}
	base = IngressBase(s.Relay(), key)
	var h http.Handler = options.Ingress(svc, base)
	return &connector.Ingress{URL: s.Relay(), Key: key, Handler: h}, base
}
