package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/cml-x/rmia-cli/internal/filestore"
)

// ErrNotSignedIn is returned when no credentials are stored.
var ErrNotSignedIn = errors.New("not signed in: run rmia login")

// FileStore keeps the credentials in one file that only the user can read.
type FileStore struct {
	Path string
}

func (s FileStore) Load() (Credentials, error) {
	data, err := filestore.Read(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Credentials{}, ErrNotSignedIn
	}
	if err != nil {
		return Credentials{}, err
	}
	var c Credentials
	if err := json.Unmarshal(data, &c); err != nil {
		return Credentials{}, fmt.Errorf("%s cannot be read, run rmia login again: %w", s.Path, err)
	}
	return c, nil
}

// Save writes the file whole, through a temporary file of its own, so that neither a crash nor
// another rmia writing at the same time leaves half of it.
func (s FileStore) Save(c Credentials) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return filestore.WriteDurable(s.Path, data, 0o600)
}

// Lock keeps the other rmia from renewing the session while this one does.
func (s FileStore) Lock(ctx context.Context) (func(), error) { return filestore.Lock(ctx, s.Path) }

func (s FileStore) Delete() error {
	err := os.Remove(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
