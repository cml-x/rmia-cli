package cli

import (
	"os"
	"strings"
	"testing"
)

func TestRemoteInitMakesTheKeyOnceAndPrintsItsPublicKey(t *testing.T) {
	registry := &fakeRegistry{}
	home := t.TempDir()
	first, err := runIn(t, home, registry, "remote", "init")
	if err != nil {
		t.Fatal(err)
	}
	private, err := os.ReadFile(remoteKey(home))
	if err != nil {
		t.Fatal(err)
	}
	public, err := os.ReadFile(remoteKey(home) + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(public), "ssh-ed25519 ") || !strings.Contains(first, string(public)) {
		t.Fatalf("out = %s, public = %s", first, public)
	}
	if strings.Contains(first, "PRIVATE KEY") {
		t.Fatalf("the private key is printed: %s", first)
	}
	second, err := runIn(t, home, registry, "remote", "init")
	if err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(remoteKey(home))
	if string(again) != string(private) || !strings.Contains(second, "in place") || !strings.Contains(second, string(public)) {
		t.Fatalf("the key changed or is not printed again: %s", second)
	}
}

func TestRemoteCommandsUseTheKeyOfRemoteInit(t *testing.T) {
	home := t.TempDir()
	f := sshFlags{host: "203.0.113.10", user: "ubuntu"}
	target, err := f.target(home)
	if err != nil || target.KeyPath != "" {
		t.Fatalf("without a key of rmia: %+v, %v", target, err)
	}
	if _, _, err := ensureRemoteKey(remoteKey(home)); err != nil {
		t.Fatal(err)
	}
	if target, _ = f.target(home); target.KeyPath != remoteKey(home) {
		t.Fatalf("key = %q", target.KeyPath)
	}
	f.key = "~/.ssh/other"
	if target, _ = f.target(home); target.KeyPath != "~/.ssh/other" {
		t.Fatalf("--ssh-key not kept: %q", target.KeyPath)
	}
}
