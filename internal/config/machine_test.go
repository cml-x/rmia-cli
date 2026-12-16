package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMoveMachineFilesTakesTheServersAndAddonsOutOfConfig(t *testing.T) {
	home := t.TempDir()
	old := `{"platformUrl":"https://platform.rmia.io","org":{"id":"org-1"},
"remoteServers":[{"host":"203.0.113.10","user":"ubuntu","role":"k3s server"}],"remoteServer":"203.0.113.10",
"addons":[{"name":"camel","program":"/opt/camel/bin/camel"}]}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 2 {
		if err := MoveMachineFiles(ctx, home); err != nil {
			t.Fatal(err)
		}
	}
	remote, err := JSONFile[Remote]{Path: RemoteFilePath(home)}.Load()
	if err != nil || remote.Current != "203.0.113.10" || len(remote.Servers) != 1 || remote.Servers[0].Role != "k3s server" {
		t.Fatalf("remote = %+v, %v", remote, err)
	}
	addons, err := JSONFile[Addons]{Path: AddonFilePath(home)}.Load()
	if a, ok := addons.Of("camel"); err != nil || !ok || a.Program != "/opt/camel/bin/camel" {
		t.Fatalf("addons = %+v, %v", addons, err)
	}
	data, _ := os.ReadFile(filepath.Join(home, "config.json"))
	if strings.Contains(string(data), "remoteServer") || strings.Contains(string(data), "addons") || !strings.Contains(string(data), "org-1") {
		t.Fatalf("config.json = %s", data)
	}
}

func TestMoveMachineFilesLeavesANewConfigAlone(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"platformUrl":"https://platform.rmia.io"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := MoveMachineFiles(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{RemoteFilePath(home), AddonFilePath(home)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s made: %v", path, err)
		}
	}
	if err := MoveMachineFiles(context.Background(), t.TempDir()); err != nil {
		t.Fatalf("without config.json: %v", err)
	}
}
