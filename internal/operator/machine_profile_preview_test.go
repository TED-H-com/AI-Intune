package operator

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestMachineProfilePreviewAndReviewedPublication(t *testing.T) {
	service, _, _, manifestRequest := admittedOpenClawProfileService(t)
	request := machineProfileRequest(manifestRequest.Manifest, "reviewed-profile")
	preview, err := service.PreviewMachineProfile(t.Context(), MachineProfilePreviewRequest{Profile: request.Profile})
	if err != nil || preview.SchemaVersion != MachineProfilePreviewSchemaVersion ||
		preview.ProfileDigest == "" || preview.PreviewDigest == "" || preview.AlreadyPublished {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	request.ConfirmProfileID = request.Profile.ID
	request.ConfirmRevision = request.Profile.Revision
	request.PreviewDigest = preview.PreviewDigest
	result, err := service.PublishReviewedMachineProfile(t.Context(), request)
	if err != nil || result.Record.Digest != preview.ProfileDigest || result.Replayed {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	again, err := service.PreviewMachineProfile(t.Context(), MachineProfilePreviewRequest{Profile: request.Profile})
	if err != nil || !again.AlreadyPublished || again.ProfileDigest != result.Record.Digest {
		t.Fatalf("again=%+v err=%v", again, err)
	}
}

func TestReviewedMachineProfileReplaysWithoutMaterial(t *testing.T) {
	service, _, dir, manifestRequest := admittedOpenClawProfileService(t)
	request := machineProfileRequest(manifestRequest.Manifest, "reviewed-profile-replay")
	preview, err := service.PreviewMachineProfile(t.Context(), MachineProfilePreviewRequest{Profile: request.Profile})
	if err != nil {
		t.Fatal(err)
	}
	request.ConfirmProfileID, request.ConfirmRevision, request.PreviewDigest =
		request.Profile.ID, request.Profile.Revision, preview.PreviewDigest
	first, err := service.PublishReviewedMachineProfile(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, manifestRequest.Manifest.Artifact.SHA256+".tgz")); err != nil {
		t.Fatal(err)
	}
	replay, err := service.PublishReviewedMachineProfile(t.Context(), request)
	if err != nil || !replay.Replayed || replay.Record.Digest != first.Record.Digest {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestReviewedMachineProfileDurablyRejectsReviewMismatch(t *testing.T) {
	service, st, _, manifestRequest := admittedOpenClawProfileService(t)
	base := machineProfileRequest(manifestRequest.Manifest, "unused")
	preview, err := service.PreviewMachineProfile(t.Context(), MachineProfilePreviewRequest{Profile: base.Profile})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		code string
		edit func(*MachineProfilePublishRequest)
	}{
		{"confirmation", store.OperatorCodeMachineProfileConfirmationMismatch, func(r *MachineProfilePublishRequest) { r.ConfirmRevision++ }},
		{"preview", store.OperatorCodeMachineProfilePreviewStale, func(r *MachineProfilePublishRequest) { r.PreviewDigest = "sha256:bad" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := base
			request.IdempotencyKey = "reviewed-profile-reject-" + test.name
			request.ConfirmProfileID, request.ConfirmRevision, request.PreviewDigest =
				request.Profile.ID, request.Profile.Revision, preview.PreviewDigest
			test.edit(&request)
			for attempt := 0; attempt < 2; attempt++ {
				_, err := service.PublishReviewedMachineProfile(t.Context(), request)
				var rejection *store.OperatorRequestError
				if !errors.As(err, &rejection) || rejection.Code != test.code || rejection.Replayed != (attempt == 1) {
					t.Fatalf("attempt=%d err=%+v", attempt, err)
				}
			}
			var count int
			if err := st.DB().QueryRow(`SELECT COUNT(*) FROM operator_idempotency WHERE idempotency_key=?`, request.IdempotencyKey).Scan(&count); err != nil || count != 1 {
				t.Fatalf("receipts=%d err=%v", count, err)
			}
		})
	}
}

// A refusal the preview finds says the same sentence the Store gives when
// publication refuses for the same cause, never the bare code.
func TestMachineProfilePreviewAndPublishGiveTheSameSentence(t *testing.T) {
	cases := []struct {
		name  string
		code  string
		setup func(t *testing.T, service *Service, st *store.Store, dir string, manifest appcatalog.Manifest) MachineProfilePublishRequest
	}{
		{"artifact bytes removed", store.OperatorCodeCatalogArtifactUnavailable,
			func(t *testing.T, _ *Service, _ *store.Store, dir string, manifest appcatalog.Manifest) MachineProfilePublishRequest {
				if err := os.Remove(filepath.Join(dir, manifest.Artifact.SHA256+".tgz")); err != nil {
					t.Fatal(err)
				}
				return machineProfileRequest(manifest, "profile-sentence-unavailable")
			}},
		{"artifact identity differs", store.OperatorCodeCatalogArtifactMismatch,
			func(t *testing.T, _ *Service, st *store.Store, _ string, manifest appcatalog.Manifest) MachineProfilePublishRequest {
				other := manifest
				other.Version = manifest.Version + "-other"
				other.Source.Revision = other.Version
				if _, err := st.PublishCatalogManifest(other, "operator:test"); err != nil {
					t.Fatal(err)
				}
				return machineProfileRequest(other, "profile-sentence-mismatch")
			}},
		{"package not in the catalog", store.OperatorCodeMachineProfileUnresolvable,
			func(t *testing.T, _ *Service, _ *store.Store, _ string, manifest appcatalog.Manifest) MachineProfilePublishRequest {
				request := machineProfileRequest(manifest, "profile-sentence-unresolvable")
				request.Profile.Packages[0] = appcatalog.PackageRef{PackageID: "missing", Version: "1"}
				return request
			}},
		{"adapter cannot run", store.OperatorCodeCatalogAdapterUnsupported,
			func(t *testing.T, _ *Service, st *store.Store, dir string, _ appcatalog.Manifest) MachineProfilePublishRequest {
				node := nodeRuntimeManifest(writeNodeRuntimeArtifact(t, dir, "24.15.0"))
				node.Adapter = appcatalog.Adapter{Name: "unimplemented-runtime", Version: 1}
				if _, err := st.PublishCatalogManifest(node, "operator:test"); err != nil {
					t.Fatal(err)
				}
				request := machineProfileRequest(node, "profile-sentence-adapter")
				request.Profile.ID = "node-only"
				return request
			}},
		{"revision bound to other content", store.OperatorCodeMachineProfileConflict,
			func(t *testing.T, service *Service, st *store.Store, dir string, manifest appcatalog.Manifest) MachineProfilePublishRequest {
				if _, err := service.PublishMachineProfile(t.Context(), machineProfileRequest(manifest, "profile-sentence-first")); err != nil {
					t.Fatal(err)
				}
				node := nodeRuntimeManifest(writeNodeRuntimeArtifact(t, dir, "24.15.0"))
				if _, err := st.PublishCatalogManifest(node, "operator:test"); err != nil {
					t.Fatal(err)
				}
				request := machineProfileRequest(manifest, "profile-sentence-conflict")
				request.Profile.Packages = append(request.Profile.Packages,
					appcatalog.PackageRef{PackageID: node.ID, Version: node.Version})
				return request
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service, st, dir, manifestRequest := admittedOpenClawProfileService(t)
			request := tc.setup(t, service, st, dir, manifestRequest.Manifest)

			_, previewErr := service.PreviewMachineProfile(t.Context(), MachineProfilePreviewRequest{Profile: request.Profile})
			_, publishErr := service.PublishMachineProfile(t.Context(), request)
			var preview, publish *store.OperatorRequestError
			if !errors.As(previewErr, &preview) || !errors.As(publishErr, &publish) {
				t.Fatalf("preview err=%v publish err=%v", previewErr, publishErr)
			}
			if preview.Code != tc.code || publish.Code != tc.code {
				t.Fatalf("preview code=%q publish code=%q, want %q", preview.Code, publish.Code, tc.code)
			}
			if preview.Detail == preview.Code || preview.Detail != publish.Detail {
				t.Fatalf("code=%q: preview says %q, publish says %q", tc.code, preview.Detail, publish.Detail)
			}
		})
	}
}
