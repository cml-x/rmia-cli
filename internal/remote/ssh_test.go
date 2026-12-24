package remote

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func signer(t *testing.T, key crypto.Signer) ssh.Signer {
	t.Helper()
	s, err := ssh.NewSignerFromSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// sshServer answers like a server freshly installed: one host key of each type.
func sshServer(t *testing.T) (address string, hostKeys map[string]ssh.PublicKey) {
	t.Helper()
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rs, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
	hostKeys = map[string]ssh.PublicKey{}
	for _, s := range []ssh.Signer{signer(t, rs), signer(t, ec), signer(t, ed)} {
		config.AddHostKey(s)
		hostKeys[s.PublicKey().Type()] = s.PublicKey()
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				if _, chans, reqs, err := ssh.NewServerConn(conn, config); err == nil {
					go ssh.DiscardRequests(reqs)
					for c := range chans {
						c.Reject(ssh.Prohibited, "")
					}
				}
			}()
		}
	}()
	return listener.Addr().String(), hostKeys
}

func clientKey(t *testing.T) string {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func dial(t *testing.T, target Target, known string) error {
	t.Helper()
	target.User, target.KeyPath, target.KnownHosts = "root", clientKey(t), filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(target.KnownHosts, []byte(known), 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := SSHDialer{}.Dial(context.Background(), target)
	if err == nil {
		session.Close()
	}
	return err
}

func TestAHostIsKnownByAnyOfItsKeys(t *testing.T) {
	address, hostKeys := sshServer(t)
	for kind, key := range hostKeys {
		if err := dial(t, Target{Host: address}, knownhosts.Line([]string{knownhosts.Normalize(address)}, key)+"\n"); err != nil {
			t.Errorf("known by its %s key: %v", kind, err)
		}
	}
}

func TestAHostWithAnotherKeyIsRefused(t *testing.T) {
	address, _ := sshServer(t)
	public, _, _ := ed25519.GenerateKey(rand.Reader)
	other, _ := ssh.NewPublicKey(public)
	err := dial(t, Target{Host: address, AcceptNewHost: true}, knownhosts.Line([]string{knownhosts.Normalize(address)}, other)+"\n")
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("err = %v", err)
	}
}

func TestAnUnknownHostNeedsAcceptNewHost(t *testing.T) {
	address, _ := sshServer(t)
	if err := dial(t, Target{Host: address}, ""); err == nil || !strings.Contains(err.Error(), "--accept-new-host") {
		t.Fatalf("err = %v", err)
	}
	if err := dial(t, Target{Host: address, AcceptNewHost: true}, ""); err != nil {
		t.Fatal(err)
	}
}
