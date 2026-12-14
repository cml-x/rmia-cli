package hosted

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"
)

// sealer writes what the server must find again later (a registered application, a sign-in
// under way, a code) into the value it hands out, encrypted and signed with the key of the
// server. The server keeps no table of them, so any instance can read what another wrote.
type sealer struct{ aead cipher.AEAD }

func newSealer(key []byte) (*sealer, error) {
	if len(key) != 32 {
		return nil, errors.New("the key of the server is 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead}, nil
}

// sealed is what every sealed value carries: its kind, so that a code is never taken for a
// client, and the time it stops being valid, zero when it has none.
type sealed struct {
	Kind    string    `json:"k"`
	Expires time.Time `json:"e,omitzero"`
}

func (s *sealer) seal(v any) (string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nonce, nonce, plain, nil)), nil
}

var errSeal = errors.New("not a value of this server, or no longer valid")

// open reads a sealed value of the kind given into v, which embeds sealed.
func (s *sealer) open(value, kind string, v any) error {
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(data) < s.aead.NonceSize() {
		return errSeal
	}
	plain, err := s.aead.Open(nil, data[:s.aead.NonceSize()], data[s.aead.NonceSize():], nil)
	if err != nil {
		return errSeal
	}
	var head sealed
	if json.Unmarshal(plain, &head) != nil || head.Kind != kind {
		return errSeal
	}
	if !head.Expires.IsZero() && time.Now().After(head.Expires) {
		return errSeal
	}
	return json.Unmarshal(plain, v)
}
