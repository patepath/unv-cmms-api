package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/gofrs/flock"
)

type auditEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Event     string    `json:"event"`
	UserID    uint      `json:"userId,omitempty"`
	Username  string    `json:"username,omitempty"`
	Role      string    `json:"role,omitempty"`
	Method    string    `json:"method"`
	Route     string    `json:"route"`
	Path      string    `json:"path,omitempty"`
	Status    int       `json:"status"`
	ClientIP  string    `json:"clientIp,omitempty"`
}

type auditLog struct {
	dir      string
	location *time.Location
	lock     *flock.Flock
	mu       sync.Mutex
	stop     chan struct{}
	stopped  chan struct{}
}

func newAuditLog(dir string) (*auditLog, error) {
	location, err := time.LoadLocation("Asia/Bangkok")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !privateLogPermissions(info.Mode()) {
		return nil, fmt.Errorf("log directory %q must be a private directory (mode 0700)", dir)
	}
	lockPath := filepath.Join(dir, ".audit.lock")
	if info, err := os.Lstat(lockPath); err == nil {
		if !info.Mode().IsRegular() || !privateLogPermissions(info.Mode()) {
			return nil, fmt.Errorf("unsafe audit lock file %q", lockPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	lock := flock.New(lockPath)
	locked, err := lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock audit directory: %w", err)
	}
	if !locked {
		return nil, fmt.Errorf("audit directory %q is already in use", dir)
	}
	if runtime.GOOS == "windows" {
		log.Printf("audit log directory %q: ensure Windows ACLs restrict access to the service account", dir)
	}
	a := &auditLog{dir: dir, location: location, lock: lock, stop: make(chan struct{}), stopped: make(chan struct{})}
	if err := a.archiveOld(time.Now()); err != nil {
		log.Printf("audit log archive failed; will retry: %v", err)
	}
	go a.run()
	return a, nil
}

func (a *auditLog) run() {
	defer close(a.stopped)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			if err := a.archiveOld(now); err != nil {
				log.Printf("audit log archive failed; will retry: %v", err)
			}
		case <-a.stop:
			return
		}
	}
}

func (a *auditLog) Close() error {
	close(a.stop)
	<-a.stopped
	return a.lock.Close()
}

func (a *auditLog) write(kind string, event auditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	event.Timestamp = time.Now().In(a.location)
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	path := filepath.Join(a.dir, kind+"-"+event.Timestamp.Format("2006-01")+".log")
	created := false
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || !privateLogPermissions(info.Mode()) {
			return fmt.Errorf("unsafe audit log file %q", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else {
		created = true
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(data, '\n'))
	if writeErr == nil {
		writeErr = file.Sync()
	}
	writeErr = errors.Join(writeErr, file.Close())
	if writeErr == nil && created {
		writeErr = syncLogDirectory(a.dir)
	}
	return writeErr
}

func (a *auditLog) archiveOld(now time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return err
	}
	currentMonth := now.In(a.location).Format("2006-01")
	months := make(map[string][]string)
	for _, entry := range entries {
		name := entry.Name()
		var month string
		for _, prefix := range []string{"authentication-", "admin-audit-"} {
			if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".log") {
				month = strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".log")
				break
			}
		}
		if len(month) != 7 {
			continue
		}
		if _, err := time.Parse("2006-01", month); err != nil || month >= currentMonth {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !privateLogPermissions(info.Mode()) {
			return fmt.Errorf("unsafe audit log file %q", name)
		}
		months[month] = append(months[month], name)
	}
	var errs []error
	for month, names := range months {
		sort.Strings(names)
		if err := a.archiveMonth(month, names); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", month, err))
		}
	}
	return errors.Join(errs...)
}

func (a *auditLog) archiveMonth(month string, names []string) error {
	archive := filepath.Join(a.dir, "cmms-"+month+".zip")
	_, err := os.Lstat(archive)
	if errors.Is(err, os.ErrNotExist) {
		if err := a.createArchive(archive, names); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := a.verifyArchive(archive, month, names); err != nil {
		return err
	}
	if err := syncLogDirectory(a.dir); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.Remove(filepath.Join(a.dir, name)); err != nil {
			return err
		}
	}
	return syncLogDirectory(a.dir)
}

func (a *auditLog) createArchive(archive string, names []string) (result error) {
	file, err := os.CreateTemp(a.dir, ".audit-archive-*.tmp")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() {
		if err := os.Remove(temp); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}()
	writer := zip.NewWriter(file)
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			writer.Close()
			file.Close()
			return err
		}
		source, err := os.Open(filepath.Join(a.dir, name))
		if err != nil {
			writer.Close()
			file.Close()
			return err
		}
		_, copyErr := io.Copy(entry, source)
		if err := errors.Join(copyErr, source.Close()); err != nil {
			writer.Close()
			file.Close()
			return err
		}
	}
	if err := writer.Close(); err != nil {
		file.Close()
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	month := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(archive), "cmms-"), ".zip")
	if err := a.verifyArchive(temp, month, names); err != nil {
		return err
	}
	if err := os.Rename(temp, archive); err != nil {
		return err
	}
	return syncLogDirectory(a.dir)
}

func (a *auditLog) verifyArchive(path, month string, names []string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !privateLogPermissions(info.Mode()) {
		return fmt.Errorf("unsafe archive %q", path)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	expected := map[string]bool{}
	for _, name := range names {
		expected[name] = false
	}
	seen := map[string]bool{}
	for _, entry := range archive.File {
		if entry.Name != "authentication-"+month+".log" && entry.Name != "admin-audit-"+month+".log" {
			return fmt.Errorf("unexpected archive entry %q", entry.Name)
		}
		if seen[entry.Name] {
			return fmt.Errorf("duplicate archive entry %q", entry.Name)
		}
		seen[entry.Name] = true
		reader, err := entry.Open()
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, readErr := io.Copy(hash, reader)
		if err := errors.Join(readErr, reader.Close()); err != nil {
			return err
		}
		if _, ok := expected[entry.Name]; ok {
			source, err := os.Open(filepath.Join(a.dir, entry.Name))
			if err != nil {
				return err
			}
			sourceHash := sha256.New()
			_, readErr = io.Copy(sourceHash, source)
			if err := errors.Join(readErr, source.Close()); err != nil {
				return err
			}
			if !bytes.Equal(hash.Sum(nil), sourceHash.Sum(nil)) {
				return fmt.Errorf("archive does not match %q", entry.Name)
			}
			expected[entry.Name] = true
		}
	}
	for name, found := range expected {
		if !found {
			return fmt.Errorf("archive does not contain %q", name)
		}
	}
	return nil
}

func privateLogPermissions(mode os.FileMode) bool {
	return runtime.GOOS == "windows" || mode.Perm()&0077 == 0
}

func syncLogDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
