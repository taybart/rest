package pack

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"filippo.io/age"
)

// A packed server can have env vars in it (pack { env = "..." }), each encrypted
// w/ age (https://age-encryption.org). They're opened w/ the age key in KeyVar,
// or a password: age can't mix the two, so that opens a key that's in the
// manifest, which is one of the keys the vars are encrypted to.

// KeyVar is the env var w/ the age key (AGE-SECRET-KEY-...) that opens a packed
// server's env
const KeyVar = "REST_AGE_KEY"

// AskPassword asks for the password of a packed server's env, if there's no
// KeyVar (nil if there's nobody to ask)
var AskPassword func() (string, error)

// EncryptEnv puts vars in the manifest, for the age public keys in recipients,
// and for a password if it's not empty. W/ a password, or w/o recipients, a new
// key is made that opens them too, and returned
func (m *Manifest) EncryptEnv(vars map[string]string, recipients []string, password string) (key string, err error) {
	var to []age.Recipient
	for i, r := range recipients {
		parsed, err := age.ParseRecipients(strings.NewReader(r))
		if err != nil || len(parsed) != 1 {
			// (not printed: it could be the secret key)
			return "", fmt.Errorf("recipient %d isn't an age public key (age1...)", i+1)
		}
		to = append(to, parsed[0])
	}
	if password != "" || len(to) == 0 {
		var recipient age.Recipient
		if key, recipient, err = newKey(to); err != nil {
			return "", err
		}
		to = append(to, recipient)
	}
	if password != "" {
		lock, err := age.NewScryptRecipient(password)
		if err != nil {
			return "", err
		}
		if m.EnvKey, err = encrypt(key, lock); err != nil {
			return "", err
		}
	}
	m.Env = make(map[string]string, len(vars))
	for name, value := range vars {
		// (w/ its name, so a value can't be moved to another one)
		sealed, err := encrypt(name+"="+value, to...)
		if err != nil {
			return "", err
		}
		m.Env[name] = sealed
	}
	return key, nil
}

// newKey makes a key of the kind the others are (age can't mix post-quantum
// ones and older ones)
func newKey(others []age.Recipient) (key string, recipient age.Recipient, err error) {
	if len(others) > 0 {
		if _, ok := others[0].(*age.X25519Recipient); ok {
			id, err := age.GenerateX25519Identity()
			if err != nil {
				return "", nil, err
			}
			return id.String(), id.Recipient(), nil
		}
	}
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", nil, err
	}
	return id.String(), id.Recipient(), nil
}

// UseEnv sets the env vars that are in it. Ones that are already set are kept.
func (n *Pack) UseEnv() error {
	if len(n.Env) == 0 {
		return nil
	}
	ids, err := n.identities()
	if err != nil {
		return err
	}
	vars := make(map[string]string, len(n.Env))
	for _, name := range slices.Sorted(maps.Keys(n.Env)) {
		text, err := decrypt(n.Env[name], ids...)
		if _, ok := errors.AsType[*age.NoIdentityMatchError](err); ok {
			return errors.New(KeyVar + " isn't one of the keys that open its env")
		}
		if err != nil {
			return fmt.Errorf("env %s: %w", name, err)
		}
		value, ok := strings.CutPrefix(text, name+"=")
		if !ok {
			return fmt.Errorf("env %s: its value is for another name", name)
		}
		vars[name] = value
	}
	for name, value := range vars {
		if _, ok := os.LookupEnv(name); ok {
			continue
		}
		if err := os.Setenv(name, value); err != nil {
			return fmt.Errorf("env %s: %w", name, err)
		}
	}
	return nil
}

func (n *Pack) identities() ([]age.Identity, error) {
	// (a key file's contents work too, they're keys and # comments)
	if key := strings.TrimSpace(os.Getenv(KeyVar)); key != "" {
		ids, err := age.ParseIdentities(strings.NewReader(key))
		if err != nil {
			return nil, errors.New(KeyVar + " isn't an age key (AGE-SECRET-KEY-...)")
		}
		return ids, nil
	}
	if n.EnvKey == "" {
		return nil, errors.New("its env is encrypted, set " + KeyVar + " to a key that opens it")
	}
	if AskPassword == nil {
		return nil, errors.New("its env is encrypted, set " + KeyVar + " to a key that opens it, or run it in a terminal to use its password")
	}
	key, err := n.Key()
	if err != nil {
		return nil, err
	}
	return age.ParseIdentities(strings.NewReader(key))
}

// Key is the age key that its password opens (it asks for the password)
func (n *Pack) Key() (string, error) {
	switch {
	case len(n.Env) == 0:
		return "", errors.New("it has no encrypted env")
	case n.EnvKey == "":
		return "", errors.New("it wasn't packed w/ a password, so its key isn't in it")
	case AskPassword == nil:
		return "", errors.New("it asks for its password, run it in a terminal")
	}
	password, err := AskPassword()
	if err != nil {
		return "", err
	}
	wrong := errors.New("wrong password")
	if password == "" {
		return "", wrong
	}
	unlock, err := age.NewScryptIdentity(password)
	if err != nil {
		return "", err
	}
	key, err := decrypt(n.EnvKey, unlock)
	if _, ok := errors.AsType[*age.NoIdentityMatchError](err); ok {
		return "", wrong
	}
	if err != nil {
		return "", fmt.Errorf("env_key: %w", err)
	}
	return key, nil
}

func encrypt(text string, to ...age.Recipient) (string, error) {
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, to...)
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(w, text); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func decrypt(sealed string, ids ...age.Identity) (string, error) {
	src, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	r, err := age.Decrypt(bytes.NewReader(src), ids...)
	if err != nil {
		return "", err
	}
	text, err := io.ReadAll(r)
	return string(text), err
}
