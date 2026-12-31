package relay

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// CUEJACK_RELAY_VECTORS=write rewrites testdata/vectors.json.
var update = os.Getenv("CUEJACK_RELAY_VECTORS") == "write"

const (
	vectorsFile      = "testdata/vectors.json"
	noiseVectorsFile = "testdata/noise-ik-vectors.json"
)

func h(b []byte) string { return hex.EncodeToString(b) }

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func x25519(t *testing.T, s string) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.X25519().NewPrivateKey(unhex(t, s))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type noiseVector struct {
	Source           string `json:"source"`
	ProtocolName     string `json:"protocol_name"`
	InitPrologue     string `json:"init_prologue"`
	InitStatic       string `json:"init_static"`
	InitEphemeral    string `json:"init_ephemeral"`
	InitRemoteStatic string `json:"init_remote_static"`
	RespPrologue     string `json:"resp_prologue"`
	RespStatic       string `json:"resp_static"`
	RespEphemeral    string `json:"resp_ephemeral"`
	HandshakeHash    string `json:"handshake_hash"`
	Messages         []struct {
		Payload    string `json:"payload"`
		Ciphertext string `json:"ciphertext"`
	} `json:"messages"`
}

// TestNoiseVectors runs the Noise layer against the published
// Noise_IK_25519_AESGCM_SHA256 vectors: both handshake messages with
// their payloads, the handshake hash when given, and the transport
// messages, which alternate from the initiator.
func TestNoiseVectors(t *testing.T) {
	raw, err := os.ReadFile(noiseVectorsFile)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Vectors []noiseVector }
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Vectors) != 2 {
		t.Fatalf("%d vectors", len(file.Vectors))
	}
	for _, v := range file.Vectors {
		t.Run(v.Source, func(t *testing.T) {
			if v.ProtocolName != noiseProtocolName || len(v.Messages) < 3 {
				t.Fatal("not an IK vector")
			}
			rs := x25519(t, v.RespStatic)
			if h(rs.PublicKey().Bytes()) != v.InitRemoteStatic {
				t.Fatal("remote static is not the responder's")
			}
			ini := newIKInitiator(unhex(t, v.InitPrologue), x25519(t, v.InitStatic), unhex(t, v.InitRemoteStatic))
			resp := newIKResponder(unhex(t, v.RespPrologue), rs)
			m := v.Messages
			c1, err := ini.writeMessage1(x25519(t, v.InitEphemeral), unhex(t, m[0].Payload))
			if err != nil || h(c1) != m[0].Ciphertext {
				t.Fatalf("message 1: %v", err)
			}
			if p, err := resp.readMessage1(c1); err != nil || h(p) != m[0].Payload {
				t.Fatalf("read message 1: %v", err)
			}
			c2, respRecv, respSend, err := resp.writeMessage2(x25519(t, v.RespEphemeral), unhex(t, m[1].Payload))
			if err != nil || h(c2) != m[1].Ciphertext {
				t.Fatalf("message 2: %v", err)
			}
			p, iniSend, iniRecv, err := ini.readMessage2(c2)
			if err != nil || h(p) != m[1].Payload {
				t.Fatalf("read message 2: %v", err)
			}
			if !bytes.Equal(ini.sym.h, resp.sym.h) || v.HandshakeHash != "" && h(ini.sym.h) != v.HandshakeHash {
				t.Fatal("handshake hash")
			}
			for i, msg := range m[2:] {
				send, recv := iniSend, respRecv
				if i%2 == 1 {
					send, recv = respSend, iniRecv
				}
				c, err := send.encryptWithAd(nil, nil, unhex(t, msg.Payload))
				if err != nil || h(c) != msg.Ciphertext {
					t.Fatalf("transport message %d: %v", i, err)
				}
				if p, err := recv.decryptWithAd(nil, c); err != nil || h(p) != msg.Payload {
					t.Fatalf("read transport message %d: %v", i, err)
				}
			}
		})
	}
}

// The vectors are the contract with the Swift client (CuejackKit):
// fixed keys and randomness, both hello frames, the handshake hash and
// the transport keys, and the exact frames of a few messages in each
// direction. Values are lower-case hex.
type vectors struct {
	Comment       string            `json:"comment"`
	Version       int               `json:"version"`
	ProtocolName  string            `json:"noiseProtocolName"`
	ProtocolLabel string            `json:"protocolLabel"`
	Inputs        map[string]string `json:"inputs"`
	PublicKeys    map[string]string `json:"publicKeys"`
	Handshake     map[string]string `json:"handshake"`
	Reject        string            `json:"rejectUnknownKey"`
	Messages      []vectorMessage   `json:"messages"`
}

type vectorMessage struct {
	Direction string `json:"direction"` // c2m (device to Mac) or m2c
	Comment   string `json:"comment"`
	// Plaintext is the whole message, or empty when it is long; then
	// PlaintextSHA256 and the comment say how to build it.
	Plaintext       string        `json:"plaintext,omitempty"`
	PlaintextSHA256 string        `json:"plaintextSha256"`
	PlaintextLength int           `json:"plaintextLength"`
	Frames          []vectorFrame `json:"frames"`
}

type vectorFrame struct {
	Hex    string `json:"hex,omitempty"`
	SHA256 string `json:"sha256"`
	Length int    `json:"length"`
}

// counting returns n bytes start, start+1, ... (mod 256).
func counting(start byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = start + byte(i)
	}
	return b
}

// recorder is a transport that keeps what is sent.
type recorder struct{ frames [][]byte }

func (r *recorder) Send(_ context.Context, f []byte) error {
	r.frames = append(r.frames, bytes.Clone(f))
	return nil
}
func (r *recorder) Recv(context.Context) ([]byte, error) { return nil, ErrClosed }
func (r *recorder) Close() error                         { return nil }

// feeder is a transport that returns the given frames.
type feeder struct{ frames [][]byte }

func (f *feeder) Send(context.Context, []byte) error { return nil }
func (f *feeder) Recv(context.Context) ([]byte, error) {
	if len(f.frames) == 0 {
		return nil, ErrClosed
	}
	out := f.frames[0]
	f.frames = f.frames[1:]
	return out, nil
}
func (f *feeder) Close() error { return nil }

// vectorRun is one generated session: the vectors, each message's
// frames, and the Mac's and the device's receive states, unused.
type vectorRun struct {
	v                *vectors
	raw              [][][]byte
	macRecv, devRecv *cipherState
	channel          [ChannelIDSize]byte
}

func buildVectors(t *testing.T) vectorRun {
	t.Helper()
	in := map[string][]byte{
		"macStaticPrivate":       counting(0x01, 32),
		"deviceStaticPrivate":    counting(0x21, 32),
		"channelId":              counting(0x41, 16),
		"clientEphemeralPrivate": counting(0x61, 32),
		"macEphemeralPrivate":    counting(0xa1, 32),
	}
	macKey, err := newMacKey(in["macStaticPrivate"])
	if err != nil {
		t.Fatal(err)
	}
	device, err := ecdh.X25519().NewPrivateKey(in["deviceStaticPrivate"])
	if err != nil {
		t.Fatal(err)
	}
	clientRand := bytes.NewReader(append(bytes.Clone(in["channelId"]), in["clientEphemeralPrivate"]...))
	ch, err := startClient(ClientConfig{Key: device, MacKey: macKey.Public(), rand: clientRand})
	if err != nil {
		t.Fatal(err)
	}
	mh, macHello, err := respondMac(MacConfig{Key: macKey, Authorize: func(*ecdh.PublicKey) error { return nil },
		rand: bytes.NewReader(in["macEphemeralPrivate"])}, ch.hello)
	if err != nil {
		t.Fatal(err)
	}
	devSend, devRecv, err := ch.finish(macHello)
	if err != nil {
		t.Fatal(err)
	}
	// Split's keys, for a client to compare its own.
	k1, k2 := hkdf2(ch.noise.sym.ck, nil)
	ephC := x25519(t, h(in["clientEphemeralPrivate"]))
	ephM := x25519(t, h(in["macEphemeralPrivate"]))

	v := &vectors{
		Comment: "Owner relay protocol v2 test vectors. Generated by " +
			"CUEJACK_RELAY_VECTORS=write make test PKGS=./internal/relay RUN=TestVectors GATE_FRESH=1; checked by the same test and by check-vectors.swift.",
		Version:       Version,
		ProtocolName:  noiseProtocolName,
		ProtocolLabel: ProtocolV2,
		Inputs:        map[string]string{},
		PublicKeys: map[string]string{
			"macStatic": h(macKey.Public().Bytes()), "deviceStatic": h(device.PublicKey().Bytes()),
			"clientEphemeral": h(ephC.PublicKey().Bytes()), "macEphemeral": h(ephM.PublicKey().Bytes()),
		},
		Handshake: map[string]string{
			"prologue":      h(prologue("", ch.channel)),
			"clientHello":   h(ch.hello),
			"macHello":      h(macHello),
			"handshakeHash": h(ch.noise.sym.h),
			"c2mKey":        h(k1[:32]),
			"m2cKey":        h(k2[:32]),
		},
		Reject: h(reject(ch.channel, RejectUnknownKey)),
	}
	for name, b := range in {
		v.Inputs[name] = h(b)
	}

	client := newConn(&recorder{}, ch.channel, macKey.Public(), devSend, &cipherState{})
	mac := newConn(&recorder{}, ch.channel, device.PublicKey(), mh.send, &cipherState{})
	// A JSON body of 70000 bytes: {"x":"…"} with letter i of the string
	// 'a' + i mod 26.
	letters := make([]byte, 70000-len(`{"x":""}`))
	for i := range letters {
		letters[i] = 'a' + byte(i%26)
	}
	bigBody := []byte(`{"x":"` + string(letters) + `"}`)
	steps := []struct {
		comment string
		conn    *Conn
		msg     interface{ Encode() ([]byte, error) }
		raw     []byte
	}{
		{"confirmation: the device's first message, naming wire version 2 (rc.R359)", client, nil, []byte{msgConfirm, 0, 2}},
		{"call 1: a status read", client, Call{ID: 1, Op: "status.read", Args: []byte(`{}`)}, nil},
		{"reply 1", mac, Reply{ID: 1, Status: 200, Body: []byte(`{"revision":"8"}`)}, nil},
		{"call 2: a write", client, Call{ID: 2, Op: "task.cancel", Args: []byte(`{"attemptId":"att_1","generation":1,"id":"task_1"}`)}, nil},
		{"sub: the status stream from epoch e1, revision 7", client, Sub{Stream: StreamStatus, Epoch: "e1", Cursor: "7"}, nil},
		{"event 1 of sub 1: the answer, with reset", mac, Event{Stream: StreamStatus, Seq: 1, Sub: 1, Status: 200, Epoch: "e2", Cursor: "8", Reset: true, Answer: true, Body: []byte(`{"revision":"8"}`)}, nil},
		{"ack of event 1", client, Ack{Stream: StreamStatus, Seq: 1}, nil},
		{"ping 1", client, Ping{N: 1}, nil},
		{"pong 1", mac, Pong{N: 1}, nil},
		{`reply 3: {"x":"…"} of 70000 bytes, letter i of the string 'a' + i mod 26; two fragments`, mac, Reply{ID: 3, Status: 200, Body: bigBody}, nil},
		{"close: normal", mac, nil, []byte{msgClose, byte(CloseNormal)}},
	}
	var raw [][][]byte
	for _, s := range steps {
		plain := s.raw
		if s.msg != nil {
			if plain, err = s.msg.Encode(); err != nil {
				t.Fatal(err)
			}
		}
		rec := s.conn.t.(*recorder)
		rec.frames = nil
		if err := s.conn.Send(context.Background(), plain); err != nil {
			t.Fatal(err)
		}
		vm := vectorMessage{Direction: "c2m", Comment: s.comment, PlaintextLength: len(plain)}
		if s.conn == mac {
			vm.Direction = "m2c"
		}
		sum := sha256.Sum256(plain)
		vm.PlaintextSHA256 = h(sum[:])
		if len(plain) <= 512 {
			vm.Plaintext = h(plain)
		}
		for _, f := range rec.frames {
			fs := sha256.Sum256(f)
			vf := vectorFrame{SHA256: h(fs[:]), Length: len(f)}
			if len(f) <= 512 {
				vf.Hex = h(f)
			}
			vm.Frames = append(vm.Frames, vf)
		}
		v.Messages = append(v.Messages, vm)
		raw = append(raw, rec.frames)
	}
	return vectorRun{v: v, raw: raw, macRecv: mh.recv, devRecv: devRecv, channel: ch.channel}
}

// TestVectors generates the vectors and compares them with the file;
// then it opens the file's frames, in order, with the receive states of
// the same session and checks each plaintext, so the file itself is
// proven decodable. A long frame whose hex the file omits is taken from
// the generator after its hash and length match the file.
func TestVectors(t *testing.T) {
	run := buildVectors(t)
	got, err := json.MarshalIndent(run.v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if update {
		if err := os.WriteFile(vectorsFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(vectorsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs from the generated vectors; if the change is intended, write it: CUEJACK_RELAY_VECTORS=write make test PKGS=./internal/relay RUN=TestVectors GATE_FRESH=1", vectorsFile)
	}
	var file vectors
	if err := json.Unmarshal(want, &file); err != nil {
		t.Fatal(err)
	}
	receivers := map[string]*Conn{
		"c2m": newConn(&feeder{}, run.channel, nil, &cipherState{}, run.macRecv),
		"m2c": newConn(&feeder{}, run.channel, nil, &cipherState{}, run.devRecv),
	}
	for i, m := range file.Messages {
		r := receivers[m.Direction]
		var frames [][]byte
		for j, f := range m.Frames {
			b, _ := hex.DecodeString(f.Hex)
			if f.Hex == "" {
				b = run.raw[i][j]
			}
			if sum := sha256.Sum256(b); h(sum[:]) != f.SHA256 || len(b) != f.Length {
				t.Fatalf("%s: frame %d hash or length", m.Comment, j)
			}
			frames = append(frames, b)
		}
		r.t = &feeder{frames: frames}
		plain, err := r.recvMessage(context.Background())
		sum := sha256.Sum256(plain)
		if err != nil || h(sum[:]) != m.PlaintextSHA256 || (m.Plaintext != "" && h(plain) != m.Plaintext) {
			t.Fatalf("%s: %v", m.Comment, err)
		}
	}
}
