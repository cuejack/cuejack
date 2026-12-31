// Package push tells the owner's paired phones that something waits for
// the owner (docs/modules/push.md, push-apns.md): the APNs auth key and
// its custody, the sender, the payload text and the worker that decides
// what goes.
// A push is a hint, never the record: the ledger and the channel stay the
// truth, and a lost push loses only time.
package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/cuejack/cuejack/internal/relay"
)

const (
	// KeyDir is the directory of the APNs auth key under the state
	// directory, with the Mac key's custody.
	KeyDir = "push"
	// keyFile is the one file in it: the key with its ids.
	keyFile = "apns.json"
	// maxKeyFile bounds the file; an auth key is about 250 bytes.
	maxKeyFile = 8 << 10
	// MaxKeyPEM bounds the .p8 file that Import reads.
	MaxKeyPEM = 4 << 10
	// DefaultTopic is the app's bundle id.
	DefaultTopic = "dev.cuejack.ios"
)

// ErrNoKey: no APNs auth key was imported on this Mac.
var ErrNoKey = errors.New("no APNs key is imported")

// errKey is every refusal of a key's content, in fixed words: an error
// never carries a byte of the file.
var errKey = errors.New("the file is not an APNs auth key: it must be one PEM block PRIVATE KEY with a P-256 key (the .p8 file from the Apple Developer account)")

var (
	keyIDForm = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	topicForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,199}$`)
)

// Key is the APNs auth key with its ids. Every way to format it shows
// only the key id.
type Key struct {
	id, team, topic string
	priv            *ecdsa.PrivateKey
}

// ID is the key id, Team the team id and Topic the app's bundle id: none
// is a secret.
func (k *Key) ID() string    { return k.id }
func (k *Key) Team() string  { return k.team }
func (k *Key) Topic() string { return k.topic }

// The formatting methods have value receivers, so a Key and a *Key
// format alike.
func (k Key) String() string   { return "push.Key(" + k.id + ")" }
func (k Key) GoString() string { return k.String() }

// Format answers every verb with String, so %v, %+v, %#v, %x and %s of a
// key, or of a struct that holds one, show no field.
func (k Key) Format(f fmt.State, _ rune) { fmt.Fprint(f, k.String()) }

// MarshalJSON keeps a key out of every JSON document but its own file.
func (k Key) MarshalJSON() ([]byte, error) { return json.Marshal(k.String()) }

// keyDocument is the key file: the ids and the PEM as imported.
type keyDocument struct {
	V      int    `json:"v"`
	KeyID  string `json:"keyId"`
	TeamID string `json:"teamId"`
	Topic  string `json:"topic"`
	Key    string `json:"key"`
}

// ParseKey checks an auth key and its ids: pemBytes is one PEM block
// PRIVATE KEY holding a PKCS#8 P-256 key, keyID and teamID are 10
// characters of A-Z and 0-9, and topic ("" is DefaultTopic) is a bundle
// id. An error says which in fixed words.
func ParseKey(pemBytes []byte, keyID, teamID, topic string) (*Key, error) {
	if topic == "" {
		topic = DefaultTopic
	}
	switch {
	case !keyIDForm.MatchString(keyID):
		return nil, errors.New("the key id is 10 characters of A-Z and 0-9, as the Apple Developer account shows it")
	case !keyIDForm.MatchString(teamID):
		return nil, errors.New("the team id is 10 characters of A-Z and 0-9, as the Apple Developer account shows it")
	case !topicForm.MatchString(topic):
		return nil, errors.New("the topic is the app's bundle id")
	}
	block, rest := pem.Decode(pemBytes)
	if block == nil || block.Type != "PRIVATE KEY" || len(block.Headers) != 0 {
		return nil, errKey
	}
	if next, _ := pem.Decode(rest); next != nil {
		return nil, errKey
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errKey
	}
	priv, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || priv.Curve != elliptic.P256() {
		return nil, errKey
	}
	return &Key{id: keyID, team: teamID, topic: topic, priv: priv}, nil
}

// ImportKey checks the key and writes it with its ids as the Mac's APNs
// key under stateDir, replacing an earlier one in one rename.
// It returns the key; nothing is written when a check fails.
func ImportKey(stateDir string, pemBytes []byte, keyID, teamID, topic string) (*Key, error) {
	if len(pemBytes) > MaxKeyPEM {
		return nil, errKey
	}
	key, err := ParseKey(pemBytes, keyID, teamID, topic)
	if err != nil {
		return nil, err
	}
	// The file holds the block alone, encoded again: nothing else of the
	// source file is kept.
	block, _ := pem.Decode(pemBytes)
	doc, err := json.Marshal(keyDocument{V: 1, KeyID: key.id, TeamID: key.team, Topic: key.topic, Key: string(pem.EncodeToMemory(block))})
	if err != nil {
		return nil, errors.New("push: encode the key file")
	}
	dir, err := relay.OpenKeyDir(stateDir, KeyDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if err := dir.Replace(keyFile, doc); err != nil {
		return nil, err
	}
	return key, nil
}

// LoadKey reads the Mac's APNs key under stateDir with the Mac key's
// checks; ErrNoKey when none was imported. A directory or file
// that fails a check is an error, and the key is not used.
func LoadKey(stateDir string) (*Key, error) {
	// A Mac without a key has no key directory, and a read makes none.
	if _, err := os.Lstat(filepath.Join(stateDir, KeyDir)); errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoKey
	}
	dir, err := relay.OpenKeyDir(stateDir, KeyDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	raw, err := dir.Read(keyFile, maxKeyFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoKey
	}
	if err != nil {
		return nil, err
	}
	var doc keyDocument
	if json.Unmarshal(raw, &doc) != nil || doc.V != 1 {
		return nil, errors.New("push: the key file is not readable; import the key again with cuejack admin push-key")
	}
	key, err := ParseKey([]byte(doc.Key), doc.KeyID, doc.TeamID, doc.Topic)
	if err != nil {
		return nil, errors.New("push: the key file is not readable; import the key again with cuejack admin push-key")
	}
	return key, nil
}
