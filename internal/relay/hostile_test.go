package relay

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func sprint(format string, v any) string { return fmt.Sprintf(format, v) }

// dataHook applies f to device-to-Mac data frames after the
// confirmation, counting them from 0, and passes the handshake through.
func dataHook(f func(n int, frame []byte) [][]byte) hook {
	var mu sync.Mutex
	n := -1 // the confirmation
	return func(c2m bool, frame []byte) [][]byte {
		if !c2m || frame[1] != kindData {
			return [][]byte{frame}
		}
		mu.Lock()
		i := n
		n++
		mu.Unlock()
		if i < 0 {
			return [][]byte{frame}
		}
		return f(i, frame)
	}
}

// expectFailClosed sends three small messages from the device and
// checks that the Mac's first Recv fails with want, that its transport
// is closed, and that every later call fails with the same error even
// though valid frames may still be queued.
func expectFailClosed(t *testing.T, h hook, want error) {
	t.Helper()
	k := newKeys(t)
	client, mac, _, macEnd := connect(t, k.clientConfig(), k.macConfig(), h)
	if client.err != nil || mac.err != nil {
		t.Fatalf("handshake: %v / %v", client.err, mac.err)
	}
	ctx := ctxT(t)
	for i := range 3 {
		if err := client.conn.Send(ctx, []byte{msgCall, byte(i)}); err != nil {
			t.Fatal(err)
		}
	}
	// A message that arrives intact before the fault is still delivered.
	var err error
	for range 3 {
		if _, err = mac.conn.Recv(ctx); err != nil {
			break
		}
	}
	if !errors.Is(err, want) {
		t.Fatalf("first failure: %v, want %v", err, want)
	}
	if !macEnd.closed() {
		t.Fatal("transport left open after a failure")
	}
	if _, err := mac.conn.Recv(ctx); !errors.Is(err, want) {
		t.Fatalf("later recv: %v", err)
	}
	if err := mac.conn.Send(ctx, []byte{msgReply}); !errors.Is(err, want) {
		t.Fatalf("later send: %v", err)
	}
}

func TestHostileTamper(t *testing.T) {
	// Every byte position counts: header fields are the AAD.
	for name, pos := range map[string]int{
		"channel":    5,
		"sequence":   headerSize + 7,
		"ciphertext": dataHeaderSize + 1,
		"tag":        -1,
	} {
		t.Run(name, func(t *testing.T) {
			want := ErrAuth
			switch name {
			case "channel":
				want = ErrMalformed
			case "sequence":
				want = ErrSequence
			}
			expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
				if n == 1 {
					f = bytes.Clone(f)
					p := pos
					if p < 0 {
						p = len(f) - 1
					}
					f[p] ^= 0x01
				}
				return [][]byte{f}
			}), want)
		})
	}
	t.Run("final flag", func(t *testing.T) {
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			if n == 0 {
				f = bytes.Clone(f)
				f[dataHeaderSize-1] = 0 // final -> more: the AAD changes
			}
			return [][]byte{f}
		}), ErrAuth)
	})
	t.Run("unknown flag", func(t *testing.T) {
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			if n == 0 {
				f = bytes.Clone(f)
				f[dataHeaderSize-1] |= 0x80
			}
			return [][]byte{f}
		}), ErrMalformed)
	})
	t.Run("truncated", func(t *testing.T) {
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			if n == 0 {
				return [][]byte{f[:len(f)-1]}
			}
			return [][]byte{f}
		}), ErrAuth)
	})
}

func TestHostileReplayReorderDrop(t *testing.T) {
	t.Run("replay", func(t *testing.T) {
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			if n == 0 {
				return [][]byte{f, f}
			}
			return [][]byte{f}
		}), ErrSequence)
	})
	t.Run("reorder", func(t *testing.T) {
		var held []byte
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			switch n {
			case 0:
				held = f
				return nil
			case 1:
				return [][]byte{f, held}
			}
			return [][]byte{f}
		}), ErrSequence)
	})
	t.Run("drop", func(t *testing.T) {
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			if n == 1 {
				return nil
			}
			return [][]byte{f}
		}), ErrSequence)
	})
	t.Run("rewritten sequence", func(t *testing.T) {
		// Dropping a frame and renumbering the next one still fails: the
		// nonce and AAD carry the sequence.
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			switch n {
			case 1:
				return nil
			case 2:
				f = bytes.Clone(f)
				f[headerSize+7] = 2 // the dropped frame's (1 is the confirmation)
			}
			return [][]byte{f}
		}), ErrAuth)
	})
	t.Run("reflected", func(t *testing.T) {
		// A Mac frame sent back to the Mac: the directions use distinct keys.
		k := newKeys(t)
		client, mac, devEnd, macEnd := connect(t, k.clientConfig(), k.macConfig(), nil)
		if client.err != nil || mac.err != nil {
			t.Fatal(client.err, mac.err)
		}
		ctx := ctxT(t)
		// The Mac's second frame has seq 1, the Mac's next expected one.
		var frame []byte
		for range 2 {
			if err := mac.conn.Send(ctx, []byte{msgReply}); err != nil {
				t.Fatal(err)
			}
			var err error
			if frame, err = devEnd.Recv(ctx); err != nil {
				t.Fatal(err)
			}
		}
		macEnd.in <- frame
		if _, err := mac.conn.Recv(ctx); !errors.Is(err, ErrAuth) {
			t.Fatalf("reflected frame: %v", err)
		}
	})
}

// TestHostileSplice moves frames between two channels of one Mac and
// device, and from an earlier connection into a later one.
func TestHostileSplice(t *testing.T) {
	k := newKeys(t)
	a, aMac, _, _ := connect(t, k.clientConfig(), k.macConfig(), nil)
	var mu sync.Mutex
	var capture [][]byte
	tap := func(c2m bool, f []byte) [][]byte {
		if c2m && f[1] == kindData {
			mu.Lock()
			capture = append(capture, f)
			mu.Unlock()
		}
		return [][]byte{f}
	}
	b, bMac, _, bMacEnd := connect(t, k.clientConfig(), k.macConfig(), tap)
	if a.err != nil || aMac.err != nil || b.err != nil || bMac.err != nil {
		t.Fatal("handshake failed")
	}
	ctx := ctxT(t)
	if err := b.conn.Send(ctx, []byte{msgCall, 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := bMac.conn.Recv(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	frame := bytes.Clone(capture[1]) // seq 1, after the confirmation
	mu.Unlock()
	// As is: the channel id differs.
	aMacSide := aMac.conn
	aMacSide.t.(*end).in <- frame
	if _, err := aMacSide.Recv(ctx); !errors.Is(err, ErrMalformed) {
		t.Fatalf("spliced frame: %v", err)
	}
	// With the channel id rewritten: the keys differ.
	c, cMac, _, cMacEnd := connect(t, k.clientConfig(), k.macConfig(), nil)
	if c.err != nil || cMac.err != nil {
		t.Fatal("handshake failed")
	}
	id := cMac.conn.ChannelID()
	copy(frame[2:headerSize], id[:])
	cMacEnd.in <- frame
	if _, err := cMac.conn.Recv(ctx); !errors.Is(err, ErrAuth) {
		t.Fatalf("relabelled frame: %v", err)
	}
	_ = bMacEnd
}

// TestHostileHandshake covers wrong static keys, version changes,
// tampered handshake bytes, low-order keys, spliced and replayed
// handshake messages.
func TestHostileHandshake(t *testing.T) {
	k := newKeys(t)
	other := newKeys(t)
	anyDevice := func(m *MacKey) MacConfig {
		return MacConfig{Key: m, Authorize: func(*ecdh.PublicKey) error { return nil }}
	}
	rejected := func(t *testing.T, client, mac result, code RejectCode, macErr error) {
		t.Helper()
		var re *RejectError
		if !errors.As(client.err, &re) || re.Code != code || (macErr != nil && !errors.Is(mac.err, macErr)) || client.conn != nil || mac.conn != nil {
			t.Fatalf("got %v / %v", client.err, mac.err)
		}
	}

	t.Run("device pins another Mac key", func(t *testing.T) {
		// Message 1 is encrypted to the pinned key: another Mac cannot
		// read it, even one that accepts any device.
		cfg := k.clientConfig()
		cfg.MacKey = other.mac.Public()
		client, mac, _, _ := connect(t, cfg, anyDevice(k.mac), nil)
		rejected(t, client, mac, RejectMalformed, ErrAuth)
	})
	t.Run("unregistered device key", func(t *testing.T) {
		cfg := other.clientConfig()
		cfg.MacKey = k.mac.Public()
		client, mac, _, _ := connect(t, cfg, k.macConfig(), nil)
		rejected(t, client, mac, RejectUnknownKey, nil)
		if mac.err == nil {
			t.Fatal("Mac accepted an unknown key")
		}
	})
	t.Run("Mac hello from another handshake", func(t *testing.T) {
		// The relay answers with a Mac hello made for a parallel hello of
		// the same device: it does not decrypt.
		h2, err := startClient(k.clientConfig())
		if err != nil {
			t.Fatal(err)
		}
		_, foreign, err := respondMac(k.macConfig(), h2.hello)
		if err != nil {
			t.Fatal(err)
		}
		client, _, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
			if !c2m && f[1] == kindMacHello {
				g := bytes.Clone(foreign)
				copy(g[2:headerSize], f[2:headerSize])
				return [][]byte{g}
			}
			return [][]byte{f}
		})
		if !errors.Is(client.err, ErrAuth) {
			t.Fatalf("got %v", client.err)
		}
	})
	for _, v := range []byte{0, 2, 255} {
		t.Run(fmt.Sprintf("client hello version %d", v), func(t *testing.T) {
			client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
				if c2m && f[1] == kindClientHello {
					f = bytes.Clone(f)
					f[0] = v
				}
				return [][]byte{f}
			})
			rejected(t, client, mac, RejectVersion, ErrVersion)
		})
		t.Run(fmt.Sprintf("mac hello version %d", v), func(t *testing.T) {
			client, _, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
				if !c2m && f[1] == kindMacHello {
					f = bytes.Clone(f)
					f[0] = v
				}
				return [][]byte{f}
			})
			if !errors.Is(client.err, ErrVersion) {
				t.Fatalf("got %v", client.err)
			}
		})
		t.Run(fmt.Sprintf("data version %d", v), func(t *testing.T) {
			expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
				f = bytes.Clone(f)
				f[0] = v
				return [][]byte{f}
			}), ErrVersion)
		})
	}
	// Every byte of both hellos is in the handshake hash or a key: a
	// change fails a decryption on one side, and no channel exists.
	for _, tc := range []struct {
		name string
		c2m  bool
		kind byte
		pos  int
	}{
		{"client hello channel (prologue)", true, kindClientHello, 3},
		{"client ephemeral", true, kindClientHello, headerSize + 4},
		{"encrypted device key", true, kindClientHello, headerSize + dhLen + 4},
		{"device key tag", true, kindClientHello, headerSize + 2*dhLen + tagSize - 1},
		{"client payload tag", true, kindClientHello, clientHelloSize - 1},
		{"mac ephemeral", false, kindMacHello, headerSize + 4},
		{"mac payload tag", false, kindMacHello, macHelloSize - 1},
	} {
		t.Run("tamper "+tc.name, func(t *testing.T) {
			client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
				if c2m == tc.c2m && f[1] == tc.kind {
					f = bytes.Clone(f)
					f[tc.pos] ^= 0x01
				}
				return [][]byte{f}
			})
			if mac.conn != nil || mac.err == nil || client.conn != nil && tc.c2m {
				t.Fatalf("accepted: client %v, Mac %v", client.err, mac.err)
			}
		})
	}
	t.Run("low-order client ephemeral", func(t *testing.T) {
		client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
			if c2m && f[1] == kindClientHello {
				f = bytes.Clone(f)
				clear(f[headerSize : headerSize+dhLen])
			}
			return [][]byte{f}
		})
		rejected(t, client, mac, RejectMalformed, ErrAuth)
	})
	t.Run("low-order Mac ephemeral", func(t *testing.T) {
		client, _, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
			if !c2m && f[1] == kindMacHello {
				f = bytes.Clone(f)
				clear(f[headerSize : headerSize+dhLen])
			}
			return [][]byte{f}
		})
		if !errors.Is(client.err, ErrAuth) {
			t.Fatalf("got %v", client.err)
		}
	})
	t.Run("same channel id, new keys", func(t *testing.T) {
		// Two handshakes that share a channel id (a relay may repeat one)
		// still get distinct traffic keys from their fresh ephemerals.
		a, err := startClient(k.clientConfig())
		if err != nil {
			t.Fatal(err)
		}
		b, err := startClient(ClientConfig{Key: k.device, MacKey: k.mac.Public(),
			rand: bytes.NewReader(append(a.channel[:], counting(7, 32)...))})
		if err != nil || b.channel != a.channel {
			t.Fatal(err)
		}
		var keys [2][]byte
		for i, c := range []*clientHandshake{a, b} {
			_, reply, err := respondMac(k.macConfig(), c.hello)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := c.finish(reply); err != nil {
				t.Fatal(err)
			}
			keys[i], _ = hkdf2(c.noise.sym.ck, nil)
		}
		if bytes.Equal(keys[0], keys[1]) {
			t.Fatal("traffic keys repeat")
		}
	})
	t.Run("repeated hello", func(t *testing.T) {
		// A second hello where the confirmation must be.
		client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
			if c2m && f[1] == kindClientHello {
				return [][]byte{f, f}
			}
			return [][]byte{f}
		})
		if client.err != nil || mac.conn != nil || !errors.Is(mac.err, ErrMalformed) {
			t.Fatalf("got %v / %v", client.err, mac.err)
		}
	})
	t.Run("replayed handshake", func(t *testing.T) {
		// An old hello and confirmation, replayed to the Mac: the hello
		// still decrypts (IK's first message can be replayed), but the
		// Mac's new ephemeral key makes new transport keys, so the old
		// confirmation fails and no channel exists.
		var mu sync.Mutex
		var old [][]byte
		client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
			if c2m {
				mu.Lock()
				old = append(old, f)
				mu.Unlock()
			}
			return [][]byte{f}
		})
		if client.err != nil || mac.err != nil {
			t.Fatal(client.err, mac.err)
		}
		_, macEnd := relayPair(nil)
		defer macEnd.Close()
		macEnd.in <- old[0]
		macEnd.in <- old[1]
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c, err := Accept(ctx, macEnd, k.macConfig()); c != nil || !errors.Is(err, ErrAuth) {
			t.Fatalf("replayed handshake: %v", err)
		}
	})
}

func TestHostileOversize(t *testing.T) {
	t.Run("frame", func(t *testing.T) {
		expectFailClosed(t, dataHook(func(n int, f []byte) [][]byte {
			if n == 0 {
				f = append(bytes.Clone(f), make([]byte, MaxFrame)...)
			}
			return [][]byte{f}
		}), ErrTooLarge)
	})
	t.Run("hello", func(t *testing.T) {
		k := newKeys(t)
		client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(c2m bool, f []byte) [][]byte {
			if c2m && f[1] == kindClientHello {
				f = append(bytes.Clone(f), 0)
			}
			return [][]byte{f}
		})
		var re *RejectError
		if !errors.As(client.err, &re) || re.Code != RejectMalformed || !errors.Is(mac.err, ErrMalformed) {
			t.Fatalf("got %v / %v", client.err, mac.err)
		}
	})
	t.Run("message", func(t *testing.T) {
		// An authenticated peer that never ends a message: the receiver
		// stops at MaxMessage, before it keeps more.
		k := newKeys(t)
		client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), nil)
		if client.err != nil || mac.err != nil {
			t.Fatal(client.err, mac.err)
		}
		ctx := ctxT(t)
		go func() {
			chunk := make([]byte, MaxFragment)
			for {
				c := client.conn
				c.sendMu.Lock()
				frame := frameHeader(kindData, c.channel)
				frame = append(binary.BigEndian.AppendUint64(frame, c.send.n), 0) // never final
				frame, _ = c.send.encryptWithAd(frame, bytes.Clone(frame), chunk)
				c.sendMu.Unlock()
				if c.t.Send(ctx, frame) != nil {
					return
				}
			}
		}()
		if _, err := mac.conn.Recv(ctx); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("endless message: %v", err)
		}
		if n := mac.conn.recv.n - 1; n > MaxMessage/MaxFragment+1 { // less the confirmation
			t.Fatalf("read %d frames", n)
		}
	})
}
