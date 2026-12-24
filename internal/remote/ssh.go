package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Target is a host to reach over SSH, with a key only.
type Target struct {
	Host          string // host or host:port
	User          string
	KeyPath       string // empty: the keys of the SSH agent
	KnownHosts    string // empty: ~/.ssh/known_hosts
	AcceptNewHost bool
}

// Address is host:port, port 22 unless the host names another.
func (t Target) Address() string {
	if _, _, err := net.SplitHostPort(t.Host); err == nil {
		return t.Host
	}
	return net.JoinHostPort(t.Host, "22")
}

// Hostname is the host without its port.
func (t Target) Hostname() string {
	if host, _, err := net.SplitHostPort(t.Host); err == nil {
		return host
	}
	return t.Host
}

// Session is an open connection to a host.
type Session interface {
	Runner
	Close() error
}

// SSHDialer opens SSH sessions. Passphrase is asked for a key that has one.
type SSHDialer struct {
	Passphrase func(keyPath string) ([]byte, error)
	Timeout    time.Duration
}

func (d SSHDialer) Dial(ctx context.Context, t Target) (Session, error) {
	auth, err := d.authMethod(t.KeyPath)
	if err != nil {
		return nil, err
	}
	hostKey, algorithms, err := hostKeyCheck(t)
	if err != nil {
		return nil, err
	}
	timeout := d.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	cfg := &ssh.ClientConfig{User: t.User, Auth: []ssh.AuthMethod{auth}, HostKeyCallback: hostKey, HostKeyAlgorithms: algorithms, Timeout: timeout}

	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", t.Address())
	if err != nil {
		return nil, fmt.Errorf("%s cannot be reached: %w", t.Address(), err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, t.Address(), cfg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("SSH to %s@%s: %w", t.User, t.Address(), err)
	}
	return &sshSession{client: ssh.NewClient(c, chans, reqs)}, nil
}

func (d SSHDialer) authMethod(keyPath string) (ssh.AuthMethod, error) {
	if keyPath == "" {
		sock := os.Getenv("SSH_AUTH_SOCK")
		if sock == "" {
			return nil, errors.New("no SSH key: make one with rmia remote init, give --ssh-key or start an SSH agent")
		}
		conn, err := net.Dial("unix", sock)
		if err != nil {
			return nil, fmt.Errorf("the SSH agent cannot be reached: %w", err)
		}
		return ssh.PublicKeysCallback(agent.NewClient(conn).Signers), nil
	}
	pem, err := os.ReadFile(expandHome(keyPath))
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(pem)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) && d.Passphrase != nil {
		passphrase, perr := d.Passphrase(keyPath)
		if perr != nil {
			return nil, perr
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, passphrase)
	}
	if err != nil {
		return nil, fmt.Errorf("%s cannot be used: %w", keyPath, err)
	}
	return ssh.PublicKeys(signer), nil
}

// A host is known by its line in known_hosts. A host not listed is refused, or added with
// AcceptNewHost; a host whose key has changed is always refused. The algorithms put first the types
// of key listed for the host: a server has a key of each type, and known_hosts often lists one.
func hostKeyCheck(t Target) (ssh.HostKeyCallback, []string, error) {
	file := t.KnownHosts
	if file == "" {
		file = expandHome("~/.ssh/known_hosts")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	f.Close()
	check, err := knownhosts.New(file)
	if err != nil {
		return nil, nil, fmt.Errorf("%s cannot be read: %w", file, err)
	}
	algorithms, err := hostKeyAlgorithms(check, t.Address())
	if err != nil {
		return nil, nil, err
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)
		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return err
		}
		if len(keyErr.Want) > 0 {
			return fmt.Errorf("the key of %s is not the one in %s: refused", hostname, file)
		}
		if !t.AcceptNewHost {
			return fmt.Errorf("%s is not in %s (key %s): check it, then run again with --accept-new-host",
				hostname, file, ssh.FingerprintSHA256(key))
		}
		line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key)
		out, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = fmt.Fprintln(out, line)
		return err
	}, algorithms, nil
}

// hostKeyAlgorithms reads the keys listed for a host by checking a key that none can be.
func hostKeyAlgorithms(check ssh.HostKeyCallback, address string) ([]string, error) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	probe, err := ssh.NewPublicKey(public)
	if err != nil {
		return nil, err
	}
	var keyErr *knownhosts.KeyError
	if !errors.As(check(address, &net.TCPAddr{IP: net.IPv4zero}, probe), &keyErr) || len(keyErr.Want) == 0 {
		return nil, nil
	}
	var algorithms []string
	for _, known := range keyErr.Want {
		if known.Key.Type() == ssh.KeyAlgoRSA {
			algorithms = append(algorithms, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
			continue
		}
		algorithms = append(algorithms, known.Key.Type())
	}
	for _, algorithm := range ssh.SupportedAlgorithms().HostKeys {
		if !slices.Contains(algorithms, algorithm) {
			algorithms = append(algorithms, algorithm)
		}
	}
	return algorithms, nil
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[2:])
}

type sshSession struct {
	client *ssh.Client
}

func (s *sshSession) Run(ctx context.Context, command string, stdin io.Reader) ([]byte, error) {
	session, err := s.client.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdin, session.Stdout, session.Stderr = stdin, &stdout, &stderr

	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case <-ctx.Done():
		_ = session.Signal(ssh.SIGTERM)
		return nil, ctx.Err()
	case err := <-done:
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			return stdout.Bytes(), &CommandError{ExitStatus: exit.ExitStatus(), Stderr: strings.TrimSpace(stderr.String())}
		}
		return stdout.Bytes(), err
	}
}

func (s *sshSession) Close() error {
	return s.client.Close()
}
