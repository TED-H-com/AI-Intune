package operatorclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/requestbudget"
)

func TestVerificationClientPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test-token")
	if err := os.WriteFile(path, []byte("cst_"+strings.Repeat("a", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	const base = "http://100.64.0.1:8787"
	for _, tc := range []struct {
		name      string
		newClient func() (*Client, error)
		short     time.Duration
	}{
		{"New", func() (*Client, error) { return New(base) }, 30 * time.Second},
		{"NewWithHTTPClient", func() (*Client, error) {
			return NewWithHTTPClient(base, &http.Client{
				Timeout:       time.Second,
				Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment},
				CheckRedirect: func(*http.Request, []*http.Request) error { return nil },
			})
		}, time.Second},
		{"NewWithTokenFile", func() (*Client, error) {
			return NewWithTokenFile("https://hub.example.test", path)
		}, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := tc.newClient()
			if err != nil {
				t.Fatal(err)
			}
			long := client.verification
			if client.http.Timeout != tc.short || long.Timeout != requestbudget.ArtifactVerification {
				t.Fatalf("timeouts %v and %v", client.http.Timeout, long.Timeout)
			}
			transport, ok := long.Transport.(*http.Transport)
			if !ok || transport != client.http.Transport || transport.Proxy != nil {
				t.Fatal("expected a shared transport with proxy disabled")
			}
			if long.CheckRedirect == nil || long.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
				t.Fatal("verification client must refuse redirects")
			}
		})
	}
}

func TestVerificationClientRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		// A distinct API error proves the client received the body for every response schema.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"code":"PREVIEW_STALE","message":"Refresh the preview"}`)
	}))
	t.Cleanup(server.Close)
	client := operatorClientForServer(t, server)
	client.http.Timeout = 150 * time.Millisecond
	client.verification.Timeout = 3 * time.Second

	ctx := t.Context()
	manifest, profile := catalogClientManifest(), catalogClientProfile()
	digest := artifactFetchClientDigest("a")
	manifestRequest := operator.CatalogManifestPublishRequest{
		Manifest: manifest, ConfirmPackageID: manifest.ID, ConfirmVersion: manifest.Version,
		PreviewDigest: digest, Reason: "Publish package",
	}
	profileRequest := operator.MachineProfilePublishRequest{
		Profile: profile, ConfirmProfileID: profile.ID, ConfirmRevision: profile.Revision,
		PreviewDigest: digest, Reason: "Publish profile",
	}
	const key = "verification-test"
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"Artifact", func() error {
			_, err := client.Artifact(ctx, manifest.Artifact.SHA256)
			return err
		}},
		{"PreviewArtifactFetch", func() error {
			_, err := client.PreviewArtifactFetch(ctx, operator.ArtifactFetchPreviewRequest{
				Name: manifest.ID, Version: manifest.Version,
			})
			return err
		}},
		{"PreviewStandardCatalogManifest", func() error {
			_, err := client.PreviewStandardCatalogManifest(ctx, operator.StandardCatalogManifestPreviewRequest{
				ArtifactSHA256: manifest.Artifact.SHA256,
			})
			return err
		}},
		{"PublishStandardCatalogManifest", func() error {
			_, err := client.PublishStandardCatalogManifest(ctx, key, manifestRequest)
			return err
		}},
		{"PublishCatalogManifest", func() error {
			_, err := client.PublishCatalogManifest(ctx, key, manifestRequest)
			return err
		}},
		{"PreviewMachineProfile", func() error {
			_, err := client.PreviewMachineProfile(ctx, operator.MachineProfilePreviewRequest{Profile: profile})
			return err
		}},
		{"PublishReviewedMachineProfile", func() error {
			_, err := client.PublishReviewedMachineProfile(ctx, key, profileRequest)
			return err
		}},
		{"PublishMachineProfile", func() error {
			_, err := client.PublishMachineProfile(ctx, key, profileRequest)
			return err
		}},
		{"PreviewDefaultProfiles", func() error {
			_, err := client.PreviewDefaultProfiles(ctx)
			return err
		}},
		{"ApplyDefaultProfiles", func() error {
			_, err := client.ApplyDefaultProfiles(ctx, key, operator.DefaultProfileApplyRequest{
				ConfirmProfileSet: operator.DefaultProfileSetID, PreviewDigest: digest, Reason: "Publish profiles",
			})
			return err
		}},
		{"PreviewMachineProfileAssignment", func() error {
			_, err := client.PreviewMachineProfileAssignment(ctx, operator.MachineProfileAssignmentPreviewRequest{
				MachineID: "machine-1", ProfileID: profile.ID, ProfileRevision: profile.Revision,
			})
			return err
		}},
		{"AssignMachineProfile", func() error {
			_, err := client.AssignMachineProfile(ctx, key, operator.MachineProfileAssignmentRequest{
				MachineID: "machine-1", ProfileID: profile.ID, ProfileRevision: profile.Revision,
				ConfirmDisplayName: "machine", PreviewDigest: digest, Reason: "Assign profile",
			})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.call()
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict || apiErr.Code != "PREVIEW_STALE" ||
				apiErr.Message != "Refresh the preview" {
				t.Fatalf("expected delayed API response, got %v", err)
			}
		})
	}
	t.Run("CatalogManifests", func(t *testing.T) {
		t.Parallel()
		_, err := client.CatalogManifests(ctx, operator.CatalogManifestListRequest{})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected client timeout, got %v", err)
		}
	})
}
