package platform

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingsAreReadFromThePlatform(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cli" || r.Header.Get("Authorization") != "" {
			t.Errorf("request = %s, authorization %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Write([]byte(`{"issuer":"https://eu.auth.rmia.io","clientId":"eu-cli","apiUrl":"https://eu.api.rmia.io","scopes":["openid","offline_access"]}`))
	}))
	defer srv.Close()

	s, err := Settings(context.Background(), srv.Client(), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if s.Issuer != "https://eu.auth.rmia.io" || s.ClientID != "eu-cli" || s.APIURL != "https://eu.api.rmia.io" || len(s.Scopes) != 2 {
		t.Fatalf("settings = %+v", s)
	}
}

func TestSettingsOfARegionWithoutTheCLI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	if _, err := Settings(context.Background(), srv.Client(), srv.URL); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err = %v", err)
	}
}

func TestIncompleteSettingsAreRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"issuer":"https://auth.rmia.io","apiUrl":"https://api.rmia.io","scopes":["openid"]}`))
	}))
	defer srv.Close()

	if _, err := Settings(context.Background(), srv.Client(), srv.URL); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("err = %v", err)
	}
}
