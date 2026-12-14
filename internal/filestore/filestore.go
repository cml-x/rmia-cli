// Package filestore keeps the files of ~/.rmia safe when many rmia run at once, as agents do: a
// file is replaced whole or not at all, a reader never sees half of one, and a change made from a
// reading is made under a lock between processes, so that none is lost.
package filestore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// LockWait is how long Lock waits for another process before giving up.
const LockWait = 2 * time.Minute

// retries are the waits between attempts at a rename or a read that another process is in the
// way of: on Windows a file being read cannot be replaced, nor read while it is.
var retries = []time.Duration{2, 5, 10, 20, 40, 80, 160, 320, 640, 1000, 1000}

// Write replaces the file whole with data, through a temporary file of its own next to it. A
// process that stops leaves the old file or the new one; a machine that loses power may lose
// the last writes, which WriteDurable keeps.
func Write(path string, data []byte, perm fs.FileMode) error { return write(path, data, perm, false) }

// WriteDurable is Write, with the data on the disk before the file is replaced: for what cannot
// be had again without the person, such as the session. It costs a flush of the disk.
func WriteDurable(path string, data []byte, perm fs.FileMode) error {
	return write(path, data, perm, true)
}

func write(path string, data []byte, perm fs.FileMode, durable bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if durable {
		if err := tmp.Sync(); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	return again(func() error { return os.Rename(name, path) })
}

// Read reads the file, waiting a little while another process replaces it.
func Read(path string) ([]byte, error) {
	var data []byte
	err := again(func() (err error) {
		f, err := openShared(path)
		if err != nil {
			return err
		}
		defer f.Close()
		data, err = io.ReadAll(f)
		return err
	})
	return data, err
}

// again runs do until it succeeds, fails for good, or the retries are spent. Only the refusals
// of a file in use are tried again; a missing file is an answer.
func again(do func() error) error {
	err := do()
	for _, wait := range retries {
		if err == nil || !inUse(err) {
			return err
		}
		time.Sleep(wait * time.Millisecond)
		err = do()
	}
	return err
}

// Lock takes the lock of path (path.lock) for this process, waiting for the others, and gives
// the function that releases it. The system releases it too if the process ends.
func Lock(ctx context.Context, path string) (release func(), err error) {
	lockPath := path + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, LockWait)
	defer cancel()
	wait := time.Millisecond
	for {
		taken, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if taken {
			return func() { unlock(f); f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("another rmia has held %s for %s: try again", lockPath, LockWait)
			}
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, 10*time.Millisecond)
	}
}
