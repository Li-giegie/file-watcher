package file_watcher

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"time"
)

type HandleFunc func(batch, batchIndex int, kind EventKind, info FileInfo) error

type FileHash interface {
	FileHash(name string) ([]byte, error)
}

type Watcher struct {
	Root          string
	CheckInterval time.Duration
	Include       []string
	Exclude       []string
	ErrHandFunc   func(err error) error
	HandleFunc    HandleFunc
	FileHash      FileHash
	cache         map[string]*FileInfo
	ctx           context.Context
	cancel        context.CancelFunc
	isRunning     atomic.Bool
}

type Option func(w *Watcher)

func NewWatcher(root string, handleFunc HandleFunc, opts ...Option) *Watcher {
	w := &Watcher{
		Root:          root,
		CheckInterval: time.Second * 3,
		HandleFunc:    handleFunc,
		FileHash:      FileHashMD5{},
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

type FileInfo struct {
	Path    string
	Name    string
	Size    int64
	IsDir   bool
	FileMod os.FileMode
	ModTime time.Time
	Hash    []byte
}

func (f *FileInfo) String() string {
	return fmt.Sprintf("Path: %s, Name: %s, Size: %d, IsDir: %t, FileMod: %s, ModTime: %s, Hash: %x", f.Path, f.Name, f.Size, f.IsDir, f.FileMod, f.FileMod.String(), f.ModTime)
}

type EventKind int

const (
	KindCreate EventKind = iota
	KindDelete
	KindModify
)

func (k EventKind) String() string {
	switch k {
	case KindCreate:
		return "CREATE"
	case KindDelete:
		return "DELETE"
	case KindModify:
		return "MODIFY"
	default:
		return "Unknown"
	}
}

func (l *Watcher) Serve(ctx context.Context) error {
	if !l.isRunning.CompareAndSwap(false, true) {
		return errors.New("watcher is already running")
	}
	defer l.isRunning.Store(false)

	l.Root = filepath.Clean(l.Root)
	if _, err := os.Stat(l.Root); err != nil {
		return err
	}
	if l.FileHash == nil {
		return errors.New("FileHash required")
	}
	if l.CheckInterval < 0 {
		return fmt.Errorf("CheckInterval cannot be less than zero")
	}
	if l.HandleFunc == nil {
		return fmt.Errorf("HandleFunc cannot be nil")
	}
	exclude, err := newRegexpSlice(l.Exclude)
	if err != nil {
		return err
	}
	include, err := newRegexpSlice(l.Include)
	if err != nil {
		return err
	}
	l.cache = make(map[string]*FileInfo)
	ticker := time.NewTicker(l.CheckInterval)
	defer ticker.Stop()

	l.ctx, l.cancel = context.WithCancel(context.Background())
	defer l.cancel()

	for batch := 0; ; batch++ {
		select {
		case <-ticker.C:
			if err = l.check(batch, exclude, include); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-l.ctx.Done():
			return nil
		}
	}
}

func (l *Watcher) check(batch int, exclude, include regexpSlice) error {
	exists := make(map[string]struct{})
	batchIndex := newCounter(-1)
	err := filepath.Walk(l.Root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if l.ErrHandFunc != nil {
				return l.ErrHandFunc(err)
			}
			return err
		}
		if len(exclude) > 0 && exclude.MatchString(path) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(include) > 0 && !include.MatchString(path) {
			return nil
		}
		exists[path] = struct{}{}
		old, ok := l.cache[path]
		if !ok {
			var hash []byte
			if !info.IsDir() {
				if hash, err = l.FileHash.FileHash(path); err != nil {
					return fmt.Errorf("file hash error: %v", err)
				}
			}
			fileInfo := FileInfo{
				Path:    path,
				Name:    info.Name(),
				Size:    info.Size(),
				IsDir:   info.IsDir(),
				FileMod: info.Mode(),
				ModTime: info.ModTime(),
				Hash:    hash,
			}
			l.cache[path] = &fileInfo
			return l.HandleFunc(batch, batchIndex.Inc(), KindCreate, fileInfo)
		}

		if old.IsDir != info.IsDir() {
			if err = l.HandleFunc(batch, batchIndex.Inc(), KindDelete, *old); err != nil {
				return err
			}
			old.Path = path
			old.Name = info.Name()
			old.Size = info.Size()
			old.ModTime = info.ModTime()
			old.IsDir = info.IsDir()
			old.FileMod = info.Mode()
			if !old.IsDir {
				hash, err := l.FileHash.FileHash(path)
				if err != nil {
					return fmt.Errorf("file hash error: %v", err)
				}
				old.Hash = hash
			}
			return l.HandleFunc(batch, batchIndex.Inc(), KindCreate, *old)
		}

		if old.IsDir {
			old.ModTime = info.ModTime()
			old.FileMod = info.Mode()
			return nil
		}

		if !old.ModTime.Equal(info.ModTime()) {
			old.ModTime = info.ModTime()
			old.Size = info.Size()
			old.FileMod = info.Mode()
			hash, err := l.FileHash.FileHash(path)
			if err != nil {
				return fmt.Errorf("file hash error: %v", err)
			}
			if !bytes.Equal(old.Hash, hash) {
				old.Hash = hash
				return l.HandleFunc(batch, batchIndex.Inc(), KindModify, *old)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, info := range l.cache {
		if _, ok := exists[info.Path]; !ok {
			delete(l.cache, info.Path)
			if err = l.HandleFunc(batch, batchIndex.Inc(), KindDelete, *info); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Watcher) Stop() {
	if l.cancel != nil {
		l.cancel()
	}
}

func newRegexpSlice(expr []string) ([]*regexp.Regexp, error) {
	regexps := make([]*regexp.Regexp, len(expr))
	for i, s := range expr {
		re, err := regexp.Compile(s)
		if err != nil {
			return nil, err
		}
		regexps[i] = re
	}
	return regexps, nil
}

type regexpSlice []*regexp.Regexp

func (reg regexpSlice) MatchString(s string) bool {
	for _, r := range reg {
		if r.MatchString(s) {
			return true
		}
	}
	return false
}

type FileHashMD5 struct{}

func (FileHashMD5) FileHash(filename string) ([]byte, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	hash := md5.New()
	if _, err = io.Copy(hash, file); err != nil {
		return nil, err
	}
	return hash.Sum(nil), nil
}

func newCounter(n int) *counter {
	var c = counter(n)
	return &c
}

type counter int

func (c *counter) Inc() int {
	*c++
	return int(*c)
}
