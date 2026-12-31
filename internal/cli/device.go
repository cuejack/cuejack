package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(
		command{"device", "enroll", "Make a one-time code (10 minutes) that pairs a device; prints its QR code on a terminal (--name, --no-qr)", deviceEnroll},
		command{"device", "list", "List the paired devices with their last use; a device paired in the last day is new", deviceList},
		command{"device", "connections", "Show the connection times that phones send while \"Send to this Mac\" is on in their Diagnostics (--device)", deviceConnections},
		command{"device", "revoke", "Revoke a device for good: its next request is refused (DEVICE)", deviceRevoke},
		command{"device", "relay-keys", "List the device relay keys that wait for your confirmation, with their fingerprints", deviceRelayKeys},
		command{"device", "confirm-key", "Confirm a waiting device relay key (--request, --fingerprint as the device shows it)", deviceConfirmKey},
	)
}

func deviceEnroll(ctx context.Context, e *env, args []string) error {
	f := e.flags("device enroll", ownerOnly)
	name := f.String("name", "", "a name for a device that does not send its own; the app sends its name")
	noQR := f.Bool("no-qr", false, "do not print the QR code")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	en, err := c.EnrollDevice(ctx, service.EnrollRequest{Name: *name})
	if err != nil {
		return err
	}
	return f.print(en, func(w io.Writer) {
		fmt.Fprintf(w, "code %s for %s, valid until %s\n", en.Code, safeText(en.Name), en.ExpiresAt)
		fmt.Fprintf(w, "pairing %s\n", en.Pairing)
		if !*noQR {
			tty, width := terminalOutput(w)
			printQR(w, en.Pairing, tty, width)
		}
		fmt.Fprintln(w, "The code works once. On the device, scan the QR code or paste the pairing text.")
	})
}

func deviceList(ctx context.Context, e *env, args []string) error {
	f := e.flags("device list", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Devices(ctx)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if len(out.Devices) == 0 {
			fmt.Fprintln(w, "no devices")
			return
		}
		tw := table(w, "DEVICE", "NAME", "STATE", "PAIRED", "LAST USED", "RELAY KEY")
		for _, d := range out.Devices {
			row(tw, d.ID, safeText(d.Name), deviceState(d), d.CreatedAt, d.UsedAt, relayKeyText(d.RelayKeyFingerprint))
		}
		tw.Flush()
	})
}

func deviceConnections(ctx context.Context, e *env, args []string) error {
	f := e.flags("device connections", ownerOnly)
	id := f.idFlag("device", "only this device")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.PhoneConnections(ctx, *id)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if len(out.Connections) == 0 {
			fmt.Fprintln(w, "no connection records; turn on \"Send to this Mac\" on the device: Settings, this Mac, Diagnostics")
		}
		for _, r := range out.Connections {
			printConnection(w, r)
		}
	})
}

// printConnection writes one record: its head, each route, the first view.
func printConnection(w io.Writer, r service.DeviceConnection) {
	parts := func(list ...any) string {
		var b []string
		for i := 0; i < len(list); i += 2 {
			if n, ok := list[i+1].(*int64); ok && n != nil {
				b = append(b, fmt.Sprintf("%s %d ms", list[i], *n))
			}
		}
		return strings.Join(b, ", ")
	}
	where := cmp.Or(r.Network, "network unknown")
	if r.VPN != nil && *r.VPN {
		where += ", VPN"
	}
	line := func(head string, rest string) { fmt.Fprintln(w, strings.TrimRight(head+rest, " :,")) }
	line(fmt.Sprintf("%s %s: %s, %s, end %s: ", time.UnixMicro(r.Start).Format("2006-01-02 15:04:05"), safeText(r.Device), r.Reason, where, r.End),
		parts("first view", r.FirstView, "life", r.Life, "ping p50", r.PingP50, "ping p95", r.PingP95))
	for _, d := range r.Routes {
		head := fmt.Sprintf("  %s %s: ", d.Kind, d.Outcome)
		if d.Steps.Proxied {
			head += "through a proxy, "
		}
		line(head, parts("wait", d.Wait, "connect", d.Connect, "DNS", d.Steps.DNS, "TCP", d.Steps.TCP, "TLS", d.Steps.TLS, "upgrade", d.Steps.Upgrade, "handshake", d.Noise))
	}
	if v := r.View; v != nil {
		line("  view: ", parts("open", r.Open, "ask", &v.Ask, "answer", &v.Answer, "apply", &v.Apply)+fmt.Sprintf(", %d bytes", v.Bytes))
	}
}

func deviceRevoke(ctx context.Context, e *env, args []string) error {
	f := e.flags("device revoke", ownerOnly)
	id := f.idFlag("device", "the device id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "device"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	d, err := c.RevokeDevice(ctx, *id)
	if err != nil {
		return err
	}
	return f.print(d, func(w io.Writer) {
		fmt.Fprintf(w, "device %s (%s) revoked at %s; its next request is refused\n", d.ID, safeText(d.Name), d.RevokedAt)
	})
}

func relayKeyText(fingerprint string) string {
	if fingerprint == "" {
		return "-"
	}
	return fingerprint
}

func deviceRelayKeys(ctx context.Context, e *env, args []string) error {
	f := e.flags("device relay-keys", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	list, err := c.RelayKeyRequests(ctx)
	if err != nil {
		return err
	}
	return f.print(list, func(w io.Writer) {
		if len(list) == 0 {
			fmt.Fprintln(w, "no relay keys wait")
			return
		}
		tw := table(w, "REQUEST", "NAME", "FINGERPRINT", "ASKED", "EXPIRES")
		for _, k := range list {
			row(tw, k.ID, safeText(k.Name), k.Fingerprint, k.CreatedAt, k.ExpiresAt)
		}
		tw.Flush()
	})
}

// deviceConfirmKey confirms a waiting key by its fingerprint as the
// device shows it: the request must still ask for a key with that
// fingerprint, and the full key goes with the confirmation.
func deviceConfirmKey(ctx context.Context, e *env, args []string) error {
	f := e.flags("device confirm-key", ownerOnly)
	id := f.idFlag("request", "the request id, as device relay-keys shows it")
	print := f.String("fingerprint", "", "the key fingerprint that the device shows")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*id, "request"), need(*print, "fingerprint")); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	list, err := c.RelayKeyRequests(ctx)
	if err != nil {
		return err
	}
	for _, k := range list {
		if k.ID == *id && k.Fingerprint == strings.ToLower(*print) {
			r, err := c.ConfirmRelayKey(ctx, k.ID, k.Key)
			if err != nil {
				return err
			}
			return f.print(r, func(w io.Writer) {
				fmt.Fprintf(w, "relay key %s of %s confirmed\n", r.Fingerprint, safeText(r.Name))
			})
		}
	}
	return fmt.Errorf("no waiting relay key has request %s and fingerprint %s; list them with cuejack device relay-keys", *id, *print)
}

func deviceState(d service.Device) string {
	switch {
	case d.RevokedAt != "":
		return "revoked " + d.RevokedAt
	case d.Expired:
		return "expired"
	case d.New:
		return "active, new"
	}
	return "active"
}
