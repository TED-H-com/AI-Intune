package errlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Writer writes the first redacted record for each fingerprint immediately.
// It combines repeats into one record per 60-second window until a window
// passes without repeats, and writes any pending repeats on Close.
type Writer struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	max     int64
	window  time.Duration
	pending map[string]Record
	timers  map[string]*time.Timer
	// written is the timestamp of the last record written in each open window.
	written map[string]time.Time
	closed  bool
	err     error
}

func NewWriter(path string) (*Writer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	// A stopped write may leave a partial JSON line. Separate it before any
	// new records are appended so the uploader can discard only that line.
	info, err := f.Stat()
	if err == nil && info.Size() > 0 {
		var last [1]byte
		_, err = f.ReadAt(last[:], info.Size()-1)
		if err == nil && last[0] != '\n' {
			_, err = f.Write([]byte{'\n'})
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Writer{path: path, file: f, max: 10 * 1024 * 1024, window: 60 * time.Second, pending: make(map[string]Record), timers: make(map[string]*time.Timer), written: make(map[string]time.Time)}, nil
}

// Write copies and redacts the entire JSON representation, including nested
// context and metadata, before retaining it. Fingerprints are always recomputed.
func (w *Writer) Write(r Record) error {
	r, _, err := r.redactedCopy(false)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return os.ErrClosed
	}
	if err != nil {
		return err
	}
	r.Fingerprint = Fingerprint(r.Component, r.Code, r.Msg)
	if r.TS.IsZero() {
		r.TS = time.Now().UTC()
	}
	if r.Count < 1 {
		r.Count = 1
	}
	key := r.Fingerprint
	if w.timers[key] != nil {
		if old, ok := w.pending[key]; ok {
			old.Count += r.Count
			r = old
		} else if !r.TS.After(w.written[key]) {
			// The Hub keeps one record per device, fingerprint and timestamp.
			// A coarse clock can repeat the time of the record just written.
			r.TS = w.written[key].Add(time.Nanosecond)
		}
		w.pending[key] = r
		return nil
	}
	if err := w.writeRecord(r); err != nil {
		return err
	}
	w.written[key] = r.TS
	w.timers[key] = time.AfterFunc(w.window, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.closed {
			return
		}
		repeats, ok := w.pending[key]
		if !ok {
			delete(w.timers, key)
			delete(w.written, key)
			return
		}
		delete(w.pending, key)
		w.err = errors.Join(w.err, w.writeRecord(repeats))
		w.written[key] = repeats.TS
		w.timers[key].Reset(w.window)
	})
	return nil
}

func (w *Writer) writeRecord(r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if w.file == nil {
		return os.ErrClosed
	}
	info, err := w.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 0 && info.Size()+int64(len(b)) > w.max {
		if err := w.file.Close(); err != nil {
			return err
		}
		rotateErr := w.rotate()
		w.file, err = os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return errors.Join(rotateErr, err)
		}
		if rotateErr != nil {
			return rotateErr
		}
	}
	_, err = w.file.Write(b)
	return err
}

func (w *Writer) rotate() error {
	for i := 4; i >= 1; i-- {
		dst := fmt.Sprintf("%s.%d", w.path, i)
		src := w.path
		if i > 1 {
			src = fmt.Sprintf("%s.%d", w.path, i-1)
		}
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return w.err
	}
	w.closed = true
	for _, timer := range w.timers {
		timer.Stop()
	}
	clear(w.timers)
	clear(w.written)
	for _, r := range w.pending {
		w.err = errors.Join(w.err, w.writeRecord(r))
	}
	clear(w.pending)
	if w.file != nil {
		w.err = errors.Join(w.err, w.file.Close())
	}
	return w.err
}
