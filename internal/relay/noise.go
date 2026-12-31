package relay

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
)

// This file is a narrow implementation of the Noise Protocol Framework
// (revision 34, noiseprotocol.org/noise.html) for one protocol only:
// Noise_IK_25519_AESGCM_SHA256. Names follow the specification's
// sections 5.1 (CipherState), 5.2 (SymmetricState) and 5.3
// (HandshakeState); the IK pattern is section 7.5:
//
//	<- s
//	...
//	-> e, es, s, ss
//	<- e, ee, se
const noiseProtocolName = "Noise_IK_25519_AESGCM_SHA256"

const (
	dhLen   = 32
	hashLen = sha256.Size
	tagSize = 16
)

// errNonce is the specification's reserved nonce 2^64-1.
var errNonce = errors.New("relay: nonce exhausted")

// cipherState is section 5.1. A nil aead is the empty key.
type cipherState struct {
	aead cipher.AEAD
	n    uint64
}

func (c *cipherState) initializeKey(k []byte) {
	block, err := aes.NewCipher(k)
	if err != nil {
		panic(err) // k is always 32 bytes
	}
	c.aead, err = cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	c.n = 0
}

// nonce is the AESGCM nonce of section 12.4: 32 bits of zeros, then n
// big-endian.
func gcmNonce(n uint64) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint64(b[4:], n)
	return b
}

// encryptWithAd appends the ciphertext of plaintext to dst.
func (c *cipherState) encryptWithAd(dst, ad, plaintext []byte) ([]byte, error) {
	if c.aead == nil {
		return append(dst, plaintext...), nil
	}
	if c.n == math.MaxUint64 {
		return nil, errNonce
	}
	out := c.aead.Seal(dst, gcmNonce(c.n), plaintext, ad)
	c.n++
	return out, nil
}

// decryptWithAd fails with ErrAuth and leaves n unchanged on a bad tag.
func (c *cipherState) decryptWithAd(ad, ciphertext []byte) ([]byte, error) {
	if c.aead == nil {
		return ciphertext, nil
	}
	if c.n == math.MaxUint64 {
		return nil, errNonce
	}
	out, err := c.aead.Open(nil, gcmNonce(c.n), ciphertext, ad)
	if err != nil {
		return nil, ErrAuth
	}
	c.n++
	return out, nil
}

// symmetricState is section 5.2.
type symmetricState struct {
	cs cipherState
	ck []byte
	h  []byte
}

func (s *symmetricState) initialize(protocolName string) {
	if len(protocolName) <= hashLen {
		s.h = make([]byte, hashLen)
		copy(s.h, protocolName)
	} else {
		sum := sha256.Sum256([]byte(protocolName))
		s.h = sum[:]
	}
	s.ck = append([]byte(nil), s.h...)
}

func hmacSHA256(key []byte, data ...[]byte) []byte {
	m := hmac.New(sha256.New, key)
	for _, d := range data {
		m.Write(d)
	}
	return m.Sum(nil)
}

// hkdf2 is section 4.3's HKDF with two outputs.
func hkdf2(ck, ikm []byte) ([]byte, []byte) {
	temp := hmacSHA256(ck, ikm)
	out1 := hmacSHA256(temp, []byte{1})
	out2 := hmacSHA256(temp, out1, []byte{2})
	return out1, out2
}

func (s *symmetricState) mixKey(ikm []byte) {
	ck, temp := hkdf2(s.ck, ikm)
	s.ck = ck
	s.cs.initializeKey(temp[:32])
}

func (s *symmetricState) mixHash(data []byte) {
	sum := sha256.Sum256(append(append([]byte(nil), s.h...), data...))
	s.h = sum[:]
}

func (s *symmetricState) encryptAndHash(dst, plaintext []byte) ([]byte, error) {
	start := len(dst)
	out, err := s.cs.encryptWithAd(dst, s.h, plaintext)
	if err != nil {
		return nil, err
	}
	s.mixHash(out[start:])
	return out, nil
}

func (s *symmetricState) decryptAndHash(ciphertext []byte) ([]byte, error) {
	plaintext, err := s.cs.decryptWithAd(s.h, ciphertext)
	if err != nil {
		return nil, err
	}
	s.mixHash(ciphertext)
	return plaintext, nil
}

// split gives the initiator-to-responder and responder-to-initiator
// cipher states.
func (s *symmetricState) split() (c1, c2 *cipherState) {
	k1, k2 := hkdf2(s.ck, nil)
	c1, c2 = &cipherState{}, &cipherState{}
	c1.initializeKey(k1[:32])
	c2.initializeKey(k2[:32])
	return c1, c2
}

// dh is X25519. crypto/ecdh refuses an all-zero result (a low-order
// public key), which ends the handshake.
func dh(priv *ecdh.PrivateKey, pub []byte) ([]byte, error) {
	p, err := ecdh.X25519().NewPublicKey(pub)
	if err != nil {
		return nil, ErrMalformed
	}
	s, err := priv.ECDH(p)
	if err != nil {
		return nil, ErrAuth
	}
	return s, nil
}

// ikHandshake is section 5.3's HandshakeState for the IK pattern. The
// initiator is the device; the responder is the Mac.
type ikHandshake struct {
	sym symmetricState
	s   *ecdh.PrivateKey // local static
	e   *ecdh.PrivateKey // local ephemeral
	rs  []byte           // remote static
	re  []byte           // remote ephemeral
}

// newIKInitiator and newIKResponder run Initialize: the prologue, then
// the pre-message "<- s" (the responder's static key).
func newIKInitiator(prologue []byte, s *ecdh.PrivateKey, responderStatic []byte) *ikHandshake {
	h := &ikHandshake{s: s, rs: responderStatic}
	h.sym.initialize(noiseProtocolName)
	h.sym.mixHash(prologue)
	h.sym.mixHash(responderStatic)
	return h
}

func newIKResponder(prologue []byte, s *ecdh.PrivateKey) *ikHandshake {
	h := &ikHandshake{s: s}
	h.sym.initialize(noiseProtocolName)
	h.sym.mixHash(prologue)
	h.sym.mixHash(s.PublicKey().Bytes())
	return h
}

func (h *ikHandshake) mixDH(priv *ecdh.PrivateKey, pub []byte) error {
	shared, err := dh(priv, pub)
	if err != nil {
		return err
	}
	h.sym.mixKey(shared)
	return nil
}

// Message 1 is e (32), encrypted s (48), encrypted payload (len+16).
const ikMessage1Min = dhLen + dhLen + tagSize + tagSize

// writeMessage1 is "-> e, es, s, ss" with payload, by the initiator.
func (h *ikHandshake) writeMessage1(e *ecdh.PrivateKey, payload []byte) ([]byte, error) {
	h.e = e
	msg := append([]byte(nil), e.PublicKey().Bytes()...)
	h.sym.mixHash(msg)
	if err := h.mixDH(e, h.rs); err != nil {
		return nil, err
	}
	msg, err := h.sym.encryptAndHash(msg, h.s.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	if err := h.mixDH(h.s, h.rs); err != nil {
		return nil, err
	}
	return h.sym.encryptAndHash(msg, payload)
}

// readMessage1 is the responder's side of message 1. It returns the
// payload; h.rs is then the initiator's authenticated static key.
func (h *ikHandshake) readMessage1(msg []byte) ([]byte, error) {
	if len(msg) < ikMessage1Min {
		return nil, ErrMalformed
	}
	h.re = msg[:dhLen]
	h.sym.mixHash(h.re)
	if err := h.mixDH(h.s, h.re); err != nil {
		return nil, err
	}
	rs, err := h.sym.decryptAndHash(msg[dhLen : 2*dhLen+tagSize])
	if err != nil {
		return nil, err
	}
	h.rs = rs
	if err := h.mixDH(h.s, h.rs); err != nil {
		return nil, err
	}
	return h.sym.decryptAndHash(msg[2*dhLen+tagSize:])
}

// Message 2 is e (32), encrypted payload (len+16).
const ikMessage2Min = dhLen + tagSize

// writeMessage2 is "<- e, ee, se" with payload, by the responder, then
// Split. It returns the responder's receive and send cipher states.
func (h *ikHandshake) writeMessage2(e *ecdh.PrivateKey, payload []byte) (msg []byte, recv, send *cipherState, err error) {
	h.e = e
	msg = append([]byte(nil), e.PublicKey().Bytes()...)
	h.sym.mixHash(msg)
	if err := h.mixDH(e, h.re); err != nil {
		return nil, nil, nil, err
	}
	if err := h.mixDH(e, h.rs); err != nil {
		return nil, nil, nil, err
	}
	if msg, err = h.sym.encryptAndHash(msg, payload); err != nil {
		return nil, nil, nil, err
	}
	recv, send = h.sym.split()
	return msg, recv, send, nil
}

// readMessage2 is the initiator's side of message 2, then Split. It
// returns the payload and the initiator's send and receive states.
func (h *ikHandshake) readMessage2(msg []byte) (payload []byte, send, recv *cipherState, err error) {
	if len(msg) < ikMessage2Min {
		return nil, nil, nil, ErrMalformed
	}
	h.re = msg[:dhLen]
	h.sym.mixHash(h.re)
	if err := h.mixDH(h.e, h.re); err != nil {
		return nil, nil, nil, err
	}
	if err := h.mixDH(h.s, h.re); err != nil {
		return nil, nil, nil, err
	}
	if payload, err = h.sym.decryptAndHash(msg[dhLen:]); err != nil {
		return nil, nil, nil, err
	}
	send, recv = h.sym.split()
	return payload, send, recv, nil
}
