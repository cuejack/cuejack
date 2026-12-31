package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeyImportAndCustody(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	if _, err := LoadKey(state); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, KeyDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a read without a key made the directory: %v", err)
	}
	pemBytes, priv := newTestKey(t)
	key, err := ImportKey(state, pemBytes, testKeyID, testTeamID, "")
	if err != nil || key.ID() != testKeyID || key.Team() != testTeamID || key.Topic() != DefaultTopic {
		t.Fatalf("import = %v %v", key, err)
	}
	dir, file := filepath.Join(state, KeyDir), filepath.Join(state, KeyDir, keyFile)
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v %v", info.Mode(), err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v %v", info.Mode(), err)
	}
	loaded, err := LoadKey(state)
	if err != nil || loaded.ID() != testKeyID || !loaded.priv.Equal(priv) {
		t.Fatalf("load = %v %v", loaded, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("the directory holds %d entries, %v: a temporary file stayed", len(entries), err)
	}

	// A second import replaces the first whole: the ids and the key.
	next, nextPriv := newTestKey(t)
	if _, err := ImportKey(state, next, "ZZZ999ZZZ9", testTeamID, "dev.example.app"); err != nil {
		t.Fatal(err)
	}
	if loaded, err = LoadKey(state); err != nil || loaded.ID() != "ZZZ999ZZZ9" || loaded.Topic() != "dev.example.app" || !loaded.priv.Equal(nextPriv) {
		t.Fatalf("after a second import = %v %v", loaded, err)
	}

	// A check that fails refuses the key; nothing is repaired.
	for name, spoil := range map[string]func(){
		"a group-readable file":   func() { os.Chmod(file, 0o640) },
		"a file that is too long": func() { os.WriteFile(file, make([]byte, maxKeyFile+1), 0o600) },
		"a file that is not JSON": func() { os.WriteFile(file, []byte("-----BEGIN "+"PRIVATE KEY-----"), 0o600) },
		"a symbolic link": func() {
			os.Rename(file, file+".real")
			os.Symlink(keyFile+".real", file)
		},
		"an open directory": func() { os.Chmod(dir, 0o755) },
	} {
		spoil()
		if _, err := LoadKey(state); err == nil || errors.Is(err, ErrNoKey) {
			t.Fatalf("%s: loaded, %v", name, err)
		}
		os.Chmod(dir, 0o700)
		os.Remove(file)
		os.Remove(file + ".real")
		if _, err := ImportKey(state, next, testKeyID, testTeamID, ""); err != nil {
			t.Fatalf("%s: import again: %v", name, err)
		}
	}
	// An import does not write through a link.
	os.Remove(file)
	outside := filepath.Join(state, "outside")
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportKey(state, next, testKeyID, testTeamID, ""); err == nil {
		t.Fatal("an import replaced a symbolic link")
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an import wrote through a link")
	}
}

func TestKeyRefusals(t *testing.T) {
	t.Parallel()
	good, priv := newTestKey(t)
	block, _ := pem.Decode(good)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaDER, _ := x509.MarshalPKCS8PrivateKey(rsaKey)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	p384DER, _ := x509.MarshalPKCS8PrivateKey(p384)
	sec1, _ := x509.MarshalECPrivateKey(priv)
	files := map[string][]byte{
		"empty":                 nil,
		"not PEM":               block.Bytes,
		"an RSA key":            pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaDER}),
		"a P-384 key":           pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p384DER}),
		"an EC PRIVATE":         pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: sec1}),
		"two blocks":            append(append([]byte{}, good...), good...),
		"a cut key":             pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: block.Bytes[:40]}),
		"a block with a header": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"}, Bytes: block.Bytes}),
		"a file too long":       append(append([]byte{}, good...), make([]byte, MaxKeyPEM)...),
	}
	state := t.TempDir()
	hidden := secrets(t, good, priv)
	for name, file := range files {
		_, err := ImportKey(state, file, testKeyID, testTeamID, "")
		if err == nil {
			t.Fatalf("%s: imported", name)
		}
		for _, s := range hidden {
			if strings.Contains(err.Error(), s) || strings.Contains(fmt.Sprintf("%#v", err), s) {
				t.Fatalf("%s: the refusal carries key text", name)
			}
		}
	}
	for _, ids := range [][3]string{{"short", testTeamID, ""}, {testKeyID, "lowercase1", ""}, {testKeyID, testTeamID, "bad topic"}, {"", "", ""}} {
		if _, err := ImportKey(state, good, ids[0], ids[1], ids[2]); err == nil {
			t.Fatalf("ids %q: imported", ids)
		}
	}
	if _, err := LoadKey(state); !errors.Is(err, ErrNoKey) {
		t.Fatalf("a refused import wrote a key: %v", err)
	}
}

func TestKeyNeverFormatsItsSecret(t *testing.T) {
	t.Parallel()
	key, pemBytes, priv := mustKey(t)
	holder := struct {
		Key  *Key
		Note string
	}{key, "x"}
	raw, err := json.Marshal(holder)
	if err != nil {
		t.Fatal(err)
	}
	outputs := []string{string(raw), key.String()}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
		outputs = append(outputs, fmt.Sprintf(verb, key), fmt.Sprintf(verb, holder), fmt.Sprintf(verb, *key), fmt.Sprintf(verb, []*Key{key}))
	}
	outputs = append(outputs, fmt.Sprint(errors.Join(fmt.Errorf("with %v and %+v", key, holder))))
	for _, out := range outputs {
		for _, s := range secrets(t, pemBytes, priv) {
			if strings.Contains(out, s) {
				t.Fatalf("a key's secret is in %q", out)
			}
		}
	}
	if !strings.Contains(key.String(), testKeyID) {
		t.Fatalf("the key names its id: %s", key)
	}
}
