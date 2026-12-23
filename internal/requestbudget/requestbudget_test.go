package requestbudget

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAllow(t *testing.T) {
	for _, tc := range []struct {
		name  string
		allow bool
	}{
		{"server deadline", false},
		{"request deadline", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.allow {
					Allow(w, 5*time.Second)
				}
				time.Sleep(500 * time.Millisecond)
				io.WriteString(w, "complete")
			}))
			server.Config.ReadTimeout = 150 * time.Millisecond
			server.Config.WriteTimeout = 150 * time.Millisecond
			server.Start()
			defer server.Close()

			resp, err := server.Client().Get(server.URL)
			if err != nil {
				if tc.allow {
					t.Fatal(err)
				}
				return
			}
			defer resp.Body.Close()
			if !tc.allow {
				t.Fatal("expected a client error after the server write deadline")
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != http.StatusOK || string(body) != "complete" {
				t.Fatalf("status %d, body %q, error %v", resp.StatusCode, body, err)
			}
		})
	}
}

func TestAllowResponseRecorder(t *testing.T) {
	w := httptest.NewRecorder()
	Allow(w, ArtifactVerification)
	io.WriteString(w, "complete")
	if w.Body.String() != "complete" {
		t.Fatalf("body %q", w.Body.String())
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	read, write time.Time
}

func (w *deadlineRecorder) SetReadDeadline(d time.Time) error {
	w.read = d
	return nil
}

func (w *deadlineRecorder) SetWriteDeadline(d time.Time) error {
	w.write = d
	return nil
}

func TestArtifactVerificationDeadlines(t *testing.T) {
	w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	earliest := time.Now().Add(10 * time.Minute)
	Allow(w, ArtifactVerification)
	latest := time.Now().Add(10 * time.Minute)
	if !w.read.Equal(w.write) || w.write.Before(earliest) || w.write.After(latest) {
		t.Fatalf("read %v and write %v, want one deadline between %v and %v", w.read, w.write, earliest, latest)
	}
}
