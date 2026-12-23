package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	artifactTestDest  = "/artifact"
	artifactChunkSize = 64 << 10
)

func testArtifactExecutors(t *testing.T, hubURL string, check func(*testing.T, execDeps)) {
	t.Helper()
	t.Run("defaultOpenClawExecutor", func(t *testing.T) {
		check(t, defaultOpenClawExecutor(hubURL, "t").deps)
	})
	t.Run("withDefaults", func(t *testing.T) {
		check(t, (openclawExecutor{deps: execDeps{hubURL: hubURL, token: "t"}}).withDefaults())
	})
}

func chunkedArtifactServer(t *testing.T, chunks int, pause time.Duration) (*httptest.Server, []byte) {
	t.Helper()
	body := make([]byte, chunks*artifactChunkSize)
	for i := range body {
		body[i] = byte(i/artifactChunkSize + 1)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := range chunks {
			if i > 0 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(pause):
				}
			}
			if _, err := w.Write(body[i*artifactChunkSize : (i+1)*artifactChunkSize]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(server.Close)
	return server, body
}

func checkArtifactDownload(t *testing.T, d execDeps, rawURL string, want []byte) {
	t.Helper()
	digest, size, err := d.downloadArtifactAtMost(t.Context(), rawURL, artifactTestDest, int64(len(want)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(want)
	if digest != hex.EncodeToString(sum[:]) || size != int64(len(want)) {
		t.Errorf("digest=%s size=%d, want %x and %d", digest, size, sum, len(want))
	}
	got, err := os.ReadFile(d.fsPath(artifactTestDest))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("downloaded file differs from the response body")
	}
}

func TestArtifactDownloadOutlivesRequestTimeout(t *testing.T) {
	server, body := chunkedArtifactServer(t, 4, 150*time.Millisecond)
	original := httpClient.Timeout
	httpClient.Timeout = 200 * time.Millisecond
	t.Cleanup(func() { httpClient.Timeout = original })

	testArtifactExecutors(t, server.URL, func(t *testing.T, d execDeps) {
		d.fsRoot = t.TempDir()
		d.downloadStall = 2 * time.Second
		rawURL := server.URL + "/artifact"
		checkArtifactDownload(t, d, rawURL, body)

		resp, err := d.httpGet(t.Context(), rawURL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if _, err := io.ReadAll(resp.Body); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("httpGet body read = %v, want deadline exceeded", err)
		}
	})
}

func blockedArtifactServer(t *testing.T, midBody bool) *httptest.Server {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if midBody {
			w.Header().Set("Content-Length", strconv.Itoa(2<<20))
			if _, err := w.Write(make([]byte, artifactChunkSize)); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(done) })
	return server
}

func checkArtifactStall(t *testing.T, midBody bool) {
	t.Helper()
	server := blockedArtifactServer(t, midBody)
	d := defaultOpenClawExecutor(server.URL, "t").deps
	d.fsRoot = t.TempDir()
	d.downloadStall = 150 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, size, err := d.downloadArtifactAtMost(ctx, server.URL+"/artifact", artifactTestDest, 2<<20)
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Errorf("download waited %s, want less than 5s", elapsed)
	}
	if !errors.Is(err, errArtifactDownloadStalled) {
		t.Fatalf("download error = %v, want a stall", err)
	}
	if got := err.Error(); got != "artifact download stalled: no data for 150ms" {
		t.Errorf("stall message = %q", got)
	}
	if strings.Contains(err.Error(), server.Listener.Addr().String()) || strings.Contains(err.Error(), "http") {
		t.Error("stall message contains the server address or protocol")
	}
	if midBody && size != artifactChunkSize {
		t.Errorf("downloaded %d bytes before the stall, want %d", size, artifactChunkSize)
	}
	if _, err := os.Stat(d.fsPath(artifactTestDest)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("destination stat = %v, want no file", err)
	}
}

func TestArtifactDownloadStallsBeforeHeaders(t *testing.T) {
	checkArtifactStall(t, false)
}

func TestArtifactDownloadStallsMidBody(t *testing.T) {
	checkArtifactStall(t, true)
}

// The pauses are a fifth of the stall window, so a loaded machine does not
// turn a steady download into a stall; the whole download still outlasts it.
func TestArtifactDownloadSlowButSteady(t *testing.T) {
	server, body := chunkedArtifactServer(t, 7, 300*time.Millisecond)
	d := defaultOpenClawExecutor(server.URL, "t").deps
	d.fsRoot = t.TempDir()
	d.downloadStall = 1500 * time.Millisecond
	start := time.Now()
	checkArtifactDownload(t, d, server.URL+"/artifact", body)
	if elapsed := time.Since(start); elapsed <= d.downloadStall {
		t.Fatalf("download lasted %s, want longer than %s", elapsed, d.downloadStall)
	}
}

// The wait for the first body bytes is counted from the response headers,
// not from the request. Each wait is a little over half the stall window, so
// the two together outlast it and a loaded machine has the other half to spare.
func TestArtifactDownloadHeadersRestartTheStallWindow(t *testing.T) {
	const wait = 1700 * time.Millisecond
	body := bytes.Repeat([]byte("a"), artifactChunkSize)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(wait)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(wait)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	d := defaultOpenClawExecutor(server.URL, "t").deps
	d.fsRoot = t.TempDir()
	d.downloadStall = 3 * time.Second
	if 2*wait <= d.downloadStall {
		t.Fatalf("the two waits (%s) must outlast the stall window (%s)", 2*wait, d.downloadStall)
	}
	checkArtifactDownload(t, d, server.URL+"/artifact", body)
}

func TestArtifactDownloadParentDeadline(t *testing.T) {
	server := blockedArtifactServer(t, false)
	d := defaultOpenClawExecutor(server.URL, "t").deps
	d.fsRoot = t.TempDir()
	d.downloadStall = 10 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, _, err := d.downloadArtifactAtMost(ctx, server.URL+"/artifact", artifactTestDest, 2<<20)
	if errors.Is(err, errArtifactDownloadStalled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("download error = %v, want the parent deadline", err)
	}
}

func TestArtifactDownloadBearerOnlyForHub(t *testing.T) {
	checkAuth := func(want ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !slices.Equal(r.Header.Values("Authorization"), want) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
	hub := httptest.NewTLSServer(checkAuth("Bearer " + agentBearer("t")))
	t.Cleanup(hub.Close)
	other := httptest.NewServer(checkAuth())
	t.Cleanup(other.Close)

	hubURL := hub.URL + "/hub"
	testArtifactExecutors(t, hubURL+"/", func(t *testing.T, d execDeps) {
		// Install the Hub's transport after constructing the executor.
		original := httpClient
		httpClient = hub.Client()
		t.Cleanup(func() { httpClient = original })
		for name, get := range map[string]execHTTPGetFunc{"httpGet": d.httpGet, "httpDownload": d.httpDownload} {
			t.Run(name, func(t *testing.T) {
				if get == nil {
					t.Fatal("missing production GET")
				}
				for _, rawURL := range []string{hubURL + "/artifact", other.URL + "/artifact"} {
					resp, err := get(t.Context(), rawURL)
					if err != nil {
						t.Fatal(err)
					}
					resp.Body.Close()
					if resp.StatusCode != http.StatusNoContent {
						t.Errorf("unexpected Authorization header for %s", rawURL)
					}
				}
			})
		}
		req, err := d.hubGetRequest(t.Context(), hubURL+"x/artifact")
		if err != nil {
			t.Fatal(err)
		}
		if len(req.Header.Values("Authorization")) != 0 {
			t.Error("Hub prefix without a slash boundary received a bearer")
		}
	})
}

func TestArtifactDownloadInjectedGetStillServesDownloads(t *testing.T) {
	body := []byte("artifact bytes")
	d := (openclawExecutor{deps: execDeps{
		httpGet: func(context.Context, string) (*http.Response, error) {
			return response(http.StatusOK, body), nil
		},
	}}).withDefaults()
	if d.httpDownload != nil {
		t.Fatal("httpDownload overrides the injected httpGet")
	}
	d.fsRoot = t.TempDir()
	checkArtifactDownload(t, d, "/artifact", body)
}
