package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func TestArtifactVerificationDeadline(t *testing.T) {
	st := boundaryStore(t)
	dbPath := filepath.Join(t.TempDir(), "hub.db")
	h := &hub{store: st, artifactsDir: artifactsDirFor(dbPath)}
	record := writeCatalogAPINodeArtifact(t, h.artifactsDir, "24.21.0")
	ui, err := web.New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	ui.SetArtifactsDir(h.artifactsDir)
	handler, err := newHubHTTPHandler(h, ui, &boundaryAuthorizer{allow: true}, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	handler = loggingMiddleware(maintenanceMiddleware(upgradeMaintenanceMarker(dbPath), handler))
	peer := net.JoinHostPort(boundaryPrincipal(operatorauth.Admin).SourceAddr, "4321")
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = peer
		handler.ServeHTTP(w, r)
	}))
	server.Config.WriteTimeout = 200 * time.Millisecond
	server.Config.ReadTimeout = 5 * time.Second
	server.Start()
	defer server.Close()

	for _, tc := range []struct {
		name, path, contentType, body string
	}{
		{"JSON", "/v1/operator/catalog-manifests/standard-preview", "application/json",
			`{"artifact_sha256":"` + record.SHA256 + `","node_runtime_version":""}`},
		{"HTML", "/apps/store/packages/preview", "application/x-www-form-urlencoded",
			"artifact_sha256=" + record.SHA256 + "&reason=Review+package"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
				tc.path, testOperatorAuthority, tc.contentType, len(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			// Let the server's write deadline expire while the handler waits for the body.
			time.Sleep(700 * time.Millisecond)
			if _, err := io.WriteString(conn, tc.body); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(record.SHA256)) {
				t.Fatalf("preview status %d, %d bytes, error %v", resp.StatusCode, len(body), err)
			}
			if tc.name == "JSON" && !json.Valid(body) || tc.name == "HTML" && !bytes.Contains(body, []byte("</html>")) {
				t.Fatal("incomplete preview")
			}
		})
	}
}
