package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type staticToken string

func (s staticToken) AccessToken(context.Context) (string, error) { return string(s), nil }

func TestRegisterClusterForABusinessUnit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/cloud/v1/clusters" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer t0k" || r.Header.Get("x-business-unit-id") != "bu-1" {
			t.Errorf("headers = %v", r.Header)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["name"] != "c1" || body["kubeConfig"] != "kc" || body["org"] != nil || body["BusinessUnit"] != nil {
			t.Errorf("body = %v", body)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"name":"c1","labels":{"rmia.io/business-unit":"bu-1"}}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL + "/", HTTP: srv.Client(), Tokens: staticToken("t0k")}
	got, err := c.RegisterCluster(context.Background(), ClusterRequest{Name: "c1", KubeConfig: "kc", BusinessUnit: "bu-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Labels["rmia.io/business-unit"] != "bu-1" {
		t.Fatalf("cluster = %+v", got)
	}
}

func TestRegisterClusterForAnOrganizationSendsNoBusinessUnit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Header["X-Business-Unit-Id"]; ok {
			t.Error("business unit header sent")
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"name":"c2"}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Tokens: staticToken("t")}
	if _, err := c.RegisterCluster(context.Background(), ClusterRequest{Name: "c2", Org: "org-1"}); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterClusterReportsTheMessageOfThePlatform(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"BusinessCode":400,"Message":"The business unit does not belong to this organization"}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Tokens: staticToken("t")}
	_, err := c.RegisterCluster(context.Background(), ClusterRequest{Name: "c"})
	if err == nil || !strings.Contains(err.Error(), "400: The business unit does not belong") {
		t.Fatalf("err = %v", err)
	}
}

func TestSetClusterAddonForAnOrganization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cloud/v1/clusters/paris-1/addons/otel/disable" || r.Header.Get("x-business-unit-id") != "" {
			t.Errorf("%s %v", r.URL.Path, r.Header)
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["org"] != "org-1" {
			t.Errorf("body = %v", body)
		}
		_, _ = w.Write([]byte(`{"addon":"otel","cluster":"paris-1","enabled":false,"changed":true}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Tokens: staticToken("t")}
	got, err := c.SetClusterAddon(context.Background(), AddonRequest{Addon: "otel", Cluster: "paris-1", Org: "org-1"})
	if err != nil || !got.Changed || got.Enabled {
		t.Fatalf("state = %+v, %v", got, err)
	}
}
