package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cml-x/rmia-cli/internal/filestore"
)

// Remote is ~/.rmia/remote/servers.json: the servers the commands of rmia remote reached from this
// machine, and the one they reach when --host is not given.
type Remote struct {
	Servers []RemoteServer `json:"servers,omitempty"`
	Current string         `json:"current,omitempty"`
}

// RemoteServer is a server reached over SSH: how to reach it and what rmia installed on it.
type RemoteServer struct {
	Host       string `json:"host"`
	User       string `json:"user"`
	SSHKey     string `json:"sshKey,omitempty"`
	KnownHosts string `json:"knownHosts,omitempty"`
	Role       string `json:"role,omitempty"`
}

// Record adds the server, or replaces the one of the same host.
func (r *Remote) Record(s RemoteServer) {
	for i, known := range r.Servers {
		if known.Host == s.Host {
			if s.Role == "" {
				s.Role = known.Role
			}
			r.Servers[i] = s
			return
		}
	}
	r.Servers = append(r.Servers, s)
}

// Of is the server recorded for a host.
func (r Remote) Of(host string) (RemoteServer, bool) {
	for _, s := range r.Servers {
		if host != "" && s.Host == host {
			return s, true
		}
	}
	return RemoteServer{}, false
}

// Addons is ~/.rmia/addons/addons.json: the command-line tools of rmia addon enable.
type Addons struct {
	Enabled []Addon `json:"enabled,omitempty"`
}

// Addon is a command-line tool enabled with rmia addon enable, and the program rmia runs for it.
type Addon struct {
	Name    string `json:"name"`
	Program string `json:"program"`
}

// Of is the addon enabled under that name.
func (a Addons) Of(name string) (Addon, bool) {
	for _, enabled := range a.Enabled {
		if enabled.Name == name {
			return enabled, true
		}
	}
	return Addon{}, false
}

// RemoteFilePath and AddonFilePath are the files of the servers and of the addons, each in a folder
// of its own.
func RemoteFilePath(home string) string { return filepath.Join(home, "remote", "servers.json") }

func AddonFilePath(home string) string { return filepath.Join(home, "addons", "addons.json") }

// JSONFile keeps a value in one JSON file of ~/.rmia; without the file, the value is empty.
type JSONFile[T any] struct {
	Path string
}

func (f JSONFile[T]) Load() (T, error) {
	var v T
	data, err := filestore.Read(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return v, fmt.Errorf("%s cannot be read: %w", f.Path, err)
	}
	return v, nil
}

// Update applies change to the file as it is now, under a lock.
func (f JSONFile[T]) Update(ctx context.Context, change func(*T)) (T, error) {
	var v T
	unlock, err := filestore.Lock(ctx, f.Path)
	if err != nil {
		return v, err
	}
	defer unlock()
	if v, err = f.Load(); err != nil {
		return v, err
	}
	change(&v)
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return v, err
	}
	return v, filestore.Write(f.Path, append(data, '\n'), 0o644)
}

// MoveMachineFiles moves the servers and the addons that rmia 0.4 and 0.5 kept in config.json to
// their own files, once.
func MoveMachineFiles(ctx context.Context, home string) error {
	path := filepath.Join(home, "config.json")
	data, err := filestore.Read(path)
	if err != nil {
		return nil
	}
	var old struct {
		RemoteServers []RemoteServer `json:"remoteServers"`
		RemoteServer  string         `json:"remoteServer"`
		Addons        []Addon        `json:"addons"`
	}
	if json.Unmarshal(data, &old) != nil || (old.RemoteServers == nil && old.RemoteServer == "" && old.Addons == nil) {
		return nil
	}
	if len(old.RemoteServers) > 0 || old.RemoteServer != "" {
		if _, err := os.Stat(RemoteFilePath(home)); errors.Is(err, fs.ErrNotExist) {
			if _, err := (JSONFile[Remote]{Path: RemoteFilePath(home)}).Update(ctx, func(r *Remote) {
				r.Servers, r.Current = old.RemoteServers, old.RemoteServer
			}); err != nil {
				return err
			}
		}
	}
	if len(old.Addons) > 0 {
		if _, err := os.Stat(AddonFilePath(home)); errors.Is(err, fs.ErrNotExist) {
			if _, err := (JSONFile[Addons]{Path: AddonFilePath(home)}).Update(ctx, func(a *Addons) {
				a.Enabled = old.Addons
			}); err != nil {
				return err
			}
		}
	}
	// Saved again, the context drops the fields it no longer has.
	_, err = ContextFile{Path: path}.Update(ctx, func(*Context) {})
	return err
}
