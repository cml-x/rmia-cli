package kubeconfig

import (
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

// What k3s writes in /etc/rancher/k3s/k3s.yaml.
const k3sKubeconfig = `apiVersion: v1
kind: Config
clusters:
- cluster:
    certificate-authority-data: Q0E=
    server: https://127.0.0.1:6443
  name: default
contexts:
- context:
    cluster: default
    user: default
  name: default
current-context: default
users:
- name: default
  user:
    client-certificate-data: Q0VSVA==
    client-key-data: S0VZ
`

func TestForPlatformPointsAtTheEndpointUnderTheName(t *testing.T) {
	out, err := ForPlatform([]byte(k3sKubeconfig), "paris-1", "198.51.100.7")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := clientcmd.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CurrentContext != "paris-1" || len(cfg.Clusters) != 1 || len(cfg.AuthInfos) != 1 {
		t.Fatalf("config = %+v", cfg)
	}
	c := cfg.Clusters["paris-1"]
	if c.Server != "https://198.51.100.7:6443" || string(c.CertificateAuthorityData) != "CA" {
		t.Fatalf("cluster = %+v", c)
	}
	if string(cfg.AuthInfos["paris-1"].ClientKeyData) != "KEY" {
		t.Fatal("the user's key was lost")
	}
}

func TestForPlatformKeepsThePortOfTheEndpoint(t *testing.T) {
	out, err := ForPlatform([]byte(k3sKubeconfig), "c", "k3s.example.com:16443")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "server: https://k3s.example.com:16443") {
		t.Fatalf("kubeconfig = %s", out)
	}
}

func TestForPlatformRefusesALoopbackServerWithoutEndpoint(t *testing.T) {
	_, err := ForPlatform([]byte(k3sKubeconfig), "c", "")
	if err == nil || !strings.Contains(err.Error(), "--endpoint") {
		t.Fatalf("err = %v", err)
	}
}

func TestForPlatformRefusesAKubeconfigWithoutContext(t *testing.T) {
	_, err := ForPlatform([]byte("apiVersion: v1\nkind: Config\n"), "c", "h")
	if err == nil {
		t.Fatal("no error")
	}
}
