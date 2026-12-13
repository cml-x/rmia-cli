package remote

import (
	"context"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

type recorder struct{ commands []string }

func (r *recorder) Run(_ context.Context, command string, _ io.Reader) ([]byte, error) {
	r.commands = append(r.commands, command)
	return nil, nil
}

func TestQuoteSurvivesTheShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip("no sh")
		}
	}
	value := `it's $HOME; "rm" -rf \ ` + "`x`"
	out, err := exec.Command("sh", "-c", "printf %s "+Quote(value)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != value {
		t.Fatalf("got %q, want %q", out, value)
	}
}

func TestAsRootUsesSudoForAnotherUser(t *testing.T) {
	r := &recorder{}
	_, _ = AsRoot(r, "ubuntu").Run(context.Background(), "cat '/etc/x'", nil)
	_, _ = AsRoot(r, "root").Run(context.Background(), "id", nil)
	if r.commands[0] != `sudo -n sh -c 'cat '"'"'/etc/x'"'"''` || r.commands[1] != "id" {
		t.Fatalf("commands = %q", r.commands)
	}
}

func TestWriteFileGoesThroughATemporaryFile(t *testing.T) {
	r := &recorder{}
	if err := WriteFile(context.Background(), r, "/etc/rancher/k3s/config.yaml", 0o600, []byte("x")); err != nil {
		t.Fatal(err)
	}
	want := "umask 077 && mkdir -p '/etc/rancher/k3s' && cat > '/etc/rancher/k3s/config.yaml.rmia-tmp' && chmod 600 '/etc/rancher/k3s/config.yaml.rmia-tmp' && mv '/etc/rancher/k3s/config.yaml.rmia-tmp' '/etc/rancher/k3s/config.yaml'"
	if !strings.EqualFold(r.commands[0], want) {
		t.Fatalf("command = %q", r.commands[0])
	}
}

func TestTargetAddressDefaultsToPort22(t *testing.T) {
	if got := (Target{Host: "198.51.100.7"}).Address(); got != "198.51.100.7:22" {
		t.Fatal(got)
	}
	if got := (Target{Host: "[2001:db8::1]:2222"}).Hostname(); got != "2001:db8::1" {
		t.Fatal(got)
	}
}
