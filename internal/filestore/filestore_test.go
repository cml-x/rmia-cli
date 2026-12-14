package filestore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

const (
	processes = 12
	rounds    = 10
)

// A helper process: it adds its entries to the file, each under the lock, as rmia does with
// config.json.
func TestMain(m *testing.M) {
	if path := os.Getenv("FILESTORE_HELPER_FILE"); path != "" {
		if err := addEntries(path, os.Getenv("FILESTORE_HELPER_ID")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func addEntries(path, id string) error {
	for round := range rounds {
		release, err := Lock(context.Background(), path)
		if err != nil {
			return err
		}
		var entries []string
		if data, err := Read(path); err == nil {
			if err := json.Unmarshal(data, &entries); err != nil {
				release()
				return fmt.Errorf("half a file read: %w", err)
			}
		}
		entries = append(entries, id+"-"+strconv.Itoa(round))
		data, _ := json.Marshal(entries)
		err = Write(path, data, 0o600)
		release()
		if err != nil {
			return err
		}
	}
	return nil
}

// Many rmia changing the same file at once: none loses what another wrote, and a reader never
// sees half a file.
func TestManyProcessesKeepEveryChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	var group sync.WaitGroup
	errs := make(chan error, processes+1)
	for i := range processes {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), "FILESTORE_HELPER_FILE="+path, "FILESTORE_HELPER_ID="+strconv.Itoa(i))
		group.Add(1)
		go func() {
			defer group.Done()
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- fmt.Errorf("%v: %s", err, out)
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			time.Sleep(time.Millisecond)
			data, err := Read(path)
			if os.IsNotExist(err) {
				continue
			}
			var entries []string
			if err == nil {
				err = json.Unmarshal(data, &entries)
			}
			if err != nil {
				errs <- fmt.Errorf("reader: %w", err)
				return
			}
		}
	}()
	group.Wait()
	close(done)
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	var entries []string
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &entries); err != nil || len(entries) != processes*rounds {
		t.Fatalf("%d entries instead of %d, %v", len(entries), processes*rounds, err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".config.json.*.tmp"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
}

func TestLockGivesUpWhenTheContextEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	release, err := Lock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Lock(ctx, path); err == nil {
		t.Fatal("a second lock was given while the first is held")
	}
}
