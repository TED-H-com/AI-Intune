package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"testing/iotest"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/blobstore"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func newArtifactStreamServer(t *testing.T, handler http.Handler, timeout time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.WriteTimeout = timeout
	srv.Start()
	t.Cleanup(srv.Close)
	srv.Client().Timeout = 15 * time.Second
	return srv
}

const testArtifactChunk = 256 << 10

func artifactStreamTestBody(size int) []byte {
	body := make([]byte, size)
	for i := range body {
		body[i] = byte(i / testArtifactChunk)
	}
	return body
}

// slowArtifactReader waits for pause before each chunk.
type slowArtifactReader struct {
	src       *bytes.Reader
	pause     time.Duration
	remaining int
}

func (r *slowArtifactReader) Read(p []byte) (int, error) {
	if r.src.Len() == 0 {
		return 0, io.EOF
	}
	if r.remaining == 0 {
		time.Sleep(r.pause)
		r.remaining = testArtifactChunk
	}
	n, err := r.src.Read(p[:min(len(p), r.remaining)])
	r.remaining -= n
	return n, err
}

func TestStreamArtifactOutlivesWriteTimeout(t *testing.T) {
	// Eight chunks, 300 ms apart: the whole body takes longer than one window
	// and eight times the write timeout, and each chunk takes a fifth of its
	// window, so a loaded machine does not end the stream. The first chunk
	// is due when the write timeout ends, so the control may lose the
	// response before its headers; that also counts as not delivered.
	const (
		pause  = 300 * time.Millisecond
		window = 1500 * time.Millisecond
	)
	body := artifactStreamTestBody(8 * testArtifactChunk)
	if whole := 8 * pause; whole <= window {
		t.Fatalf("the body takes %s and must outlast one window (%s)", whole, window)
	}
	download := func(t *testing.T, control bool) ([]byte, error) {
		t.Helper()
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			src := &slowArtifactReader{src: bytes.NewReader(body), pause: pause}
			if control {
				_, _ = io.Copy(w, src)
				return
			}
			if _, err := streamArtifactChunks(w, src, testArtifactChunk, window); err != nil {
				t.Errorf("stream artifact: %v", err)
			}
		})
		srv := newArtifactStreamServer(t, handler, 300*time.Millisecond)
		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ContentLength != int64(len(body)) {
			t.Fatalf("status=%d content-length=%d", resp.StatusCode, resp.ContentLength)
		}
		return io.ReadAll(resp.Body)
	}
	t.Run("stream", func(t *testing.T) {
		got, err := download(t, false)
		if err != nil || len(got) != len(body) || sha256.Sum256(got) != sha256.Sum256(body) {
			t.Fatalf("read %d of %d bytes, sha256=%x, err=%v", len(got), len(body), sha256.Sum256(got), err)
		}
	})
	t.Run("control", func(t *testing.T) {
		got, err := download(t, true)
		if err == nil && len(got) >= len(body) {
			t.Fatal("io.Copy delivered the entire body past the write timeout")
		}
		t.Logf("io.Copy delivered %d of %d bytes, err=%v", len(got), len(body), err)
	})
}

type zeroArtifactReader struct{}

func (zeroArtifactReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestStreamArtifactEndsWhenTheClientStops(t *testing.T) {
	const size = 256 << 20
	type result struct {
		total   int64
		err     error
		elapsed time.Duration
	}
	done := make(chan result, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		start := time.Now()
		src := io.LimitReader(zeroArtifactReader{}, size)
		total, err := streamArtifactChunks(w, src, testArtifactChunk, 300*time.Millisecond)
		done <- result{total, err, time.Since(start)}
	})
	srv := newArtifactStreamServer(t, handler, 60*time.Second)
	conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.err == nil || got.elapsed > 10*time.Second || got.total >= size {
			t.Fatalf("streamed %d bytes in %v, err=%v", got.total, got.elapsed, got.err)
		}
		t.Logf("stream stopped after %d bytes in %v", got.total, got.elapsed)
	case <-time.After(10 * time.Second):
		t.Fatal("stream still running after 10 seconds")
	}
}

func TestArtifactDownloadThroughTheHubOutlivesWriteTimeout(t *testing.T) {
	body := artifactStreamTestBody(24 << 20)
	t.Run("local", func(t *testing.T) {
		f := newJobsFixture(t, "machine-a")
		if err := os.MkdirAll(f.artifactsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		digest := hex.EncodeToString(sum[:])
		if err := os.WriteFile(filepath.Join(f.artifactsDir, digest+".tgz"), body, 0o600); err != nil {
			t.Fatal(err)
		}
		h := &hub{store: f.store, artifactsDir: f.artifactsDir}
		checkSlowArtifactDownload(t, f, h, digest, int64(len(body)))
	})
	t.Run("remote", func(t *testing.T) {
		mem := blobstore.NewMemory()
		digest := putMemoryArtifact(t, mem, body)
		f, h := newRemoteArtifactFixture(t, mem)
		if err := h.store.UpsertObjectBlob(store.ObjectBlob{
			Digest: digest, SizeBytes: int64(len(body)), ObjectKey: blobstore.ObjectKey(digest),
			Backend: mem.Name(), Kind: blobstore.KindArtifact, MediaType: "application/gzip",
		}); err != nil {
			t.Fatal(err)
		}
		checkSlowArtifactDownload(t, f, h, digest, int64(len(body)))
	})
}

func checkSlowArtifactDownload(t *testing.T, f jobsFixture, h *hub, digest string, size int64) {
	t.Helper()
	grantArtifactDownload(t, f, digest, size)
	ui, err := web.New(f.store, "hub")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newHubHTTPHandler(h, ui, &boundaryAuthorizer{}, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(filepath.Dir(f.artifactsDir), "hub.db")
	handler = loggingMiddleware(maintenanceMiddleware(upgradeMaintenanceMarker(dbPath), handler))
	srv := newArtifactStreamServer(t, handler, 300*time.Millisecond)
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/artifacts/"+digest, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.machine.token)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength != size {
		t.Fatalf("status=%d content-length=%d", resp.StatusCode, resp.ContentLength)
	}
	hash := sha256.New()
	var total int64
	for {
		n, err := io.CopyN(hash, resp.Body, 1<<20)
		total += n
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read %d of %d bytes: %v", total, size, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); total != size || got != digest {
		t.Fatalf("read %d of %d bytes, sha256=%s, want %s", total, size, got, digest)
	}
}

func TestStreamArtifactWithoutDeadlineSupport(t *testing.T) {
	body := artifactStreamTestBody(artifactStreamChunkBytes + 1)
	rec := httptest.NewRecorder()
	n, err := streamArtifact(rec, bytes.NewReader(body))
	if err != nil || n != int64(len(body)) || !bytes.Equal(rec.Body.Bytes(), body) {
		t.Fatalf("copied %d of %d bytes, err=%v", n, len(body), err)
	}
}

type artifactDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines int
}

func (w *artifactDeadlineRecorder) SetWriteDeadline(time.Time) error {
	w.deadlines++
	if w.deadlines == 1 {
		return nil
	}
	return io.ErrClosedPipe
}

func TestStreamArtifactStopsOnDeadlineRenewalError(t *testing.T) {
	w := &artifactDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	n, err := streamArtifactChunks(w, bytes.NewReader([]byte("abcdefgh")), 4, time.Second)
	if !errors.Is(err, io.ErrClosedPipe) || n != 4 || w.Body.String() != "abcd" {
		t.Fatalf("copied %d bytes, body=%q, err=%v", n, w.Body.String(), err)
	}
}

func TestStreamArtifactReturnsSourceError(t *testing.T) {
	wantErr := errors.New("source failed")
	body := []byte("partial")
	src := io.MultiReader(bytes.NewReader(body), iotest.ErrReader(wantErr))
	rec := httptest.NewRecorder()
	n, err := streamArtifactChunks(rec, src, 4, time.Second)
	if !errors.Is(err, wantErr) || n != int64(len(body)) || !bytes.Equal(rec.Body.Bytes(), body) {
		t.Fatalf("copied %d of %d bytes, err=%v", n, len(body), err)
	}
}
