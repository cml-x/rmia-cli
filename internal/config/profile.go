// Package config holds where the CLI keeps its files and which platform it talks to.
package config

import (
	"os"
	"path/filepath"
)

// Profile is the platform the CLI talks to. It is chosen at login and kept with the tokens, so
// that every later command reaches the same platform.
type Profile struct {
	Issuer   string   `json:"issuer"`
	ClientID string   `json:"clientId"`
	APIURL   string   `json:"apiUrl"`
	TokenURL string   `json:"tokenUrl,omitempty"`
	Scopes   []string `json:"scopes,omitempty"`
}

// Home is the folder of the CLI's files, ~/.rmia unless RMIA_HOME says otherwise.
func Home() (string, error) {
	if home := os.Getenv("RMIA_HOME"); home != "" {
		return home, nil
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(user, ".rmia"), nil
}

// FirstOf returns the first value that is not empty.
func FirstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
