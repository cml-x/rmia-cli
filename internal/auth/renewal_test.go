package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cml-x/rmia-cli/internal/config"
)

// A helper process: several calls at once ask for the token, as an MCP server does.
func TestMain(m *testing.M) {
	if path := os.Getenv("AUTH_HELPER_STORE"); path != "" {
		tokens := StoredTokens{Store: FileStore{Path: path}, HTTP: http.DefaultClient}
		var group sync.WaitGroup
		failed := atomic.Bool{}
		for range 4 {
			group.Add(1)
			go func() {
				defer group.Done()
				token, err := tokens.AccessToken(context.Background())
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					failed.Store(true)
					return
				}
				fmt.Println(token)
			}()
		}
		group.Wait()
		if failed.Load() {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Zitadel gives a new refresh token with each renewal and refuses the one it replaced: many rmia
// finding the session expired at once renew it once, and all go on with the new token.
func TestManyProcessesRenewTheSessionOnce(t *testing.T) {
	var renewals atomic.Int32
	var mu sync.Mutex
	current := "r0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Form.Get("refresh_token") != current {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		n := renewals.Add(1)
		current = fmt.Sprintf("r%d", n)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": fmt.Sprintf("a%d", n), "refresh_token": current, "token_type": "Bearer", "expires_in": 3600,
		})
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "credentials.json")
	expired := Credentials{
		Profile:     config.Profile{ClientID: "cli", TokenURL: srv.URL + "/token"},
		AccessToken: "a0", RefreshToken: "r0", Expiry: time.Now().Add(-time.Minute),
	}
	if err := (FileStore{Path: path}).Save(expired); err != nil {
		t.Fatal(err)
	}

	const processes = 10
	var group sync.WaitGroup
	outputs := make([]string, processes)
	errs := make([]error, processes)
	for i := range processes {
		group.Add(1)
		go func() {
			defer group.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "AUTH_HELPER_STORE="+path)
			out, err := cmd.Output()
			outputs[i] = string(out)
			if err != nil {
				if exit, ok := err.(*exec.ExitError); ok {
					err = fmt.Errorf("%v: %s", err, exit.Stderr)
				}
				errs[i] = err
			}
		}()
	}
	group.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("process %d: %v", i, err)
		}
	}
	if n := renewals.Load(); n != 1 {
		t.Fatalf("%d renewals instead of 1", n)
	}
	for i, out := range outputs {
		if strings.Fields(out)[0] != "a1" || len(strings.Fields(out)) != 4 {
			t.Fatalf("process %d got %q", i, out)
		}
	}
	saved, err := FileStore{Path: path}.Load()
	if err != nil || saved.RefreshToken != "r1" {
		t.Fatalf("saved = %+v, %v", saved, err)
	}
}
