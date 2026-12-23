package operator

import (
	"errors"
	"slices"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func writeDefaultProfileArtifacts(t *testing.T, dir string, versions map[string]string) {
	t.Helper()
	for name, version := range versions {
		standardfixture.Write(t, dir, name, version)
	}
}

var defaultProfileTestVersions = map[string]string{
	"claude-code": "2.0.10", "codex": "0.155.1", "grok": "1.0.40", "antigravity": "1.2.14", "bat-server": "3.2.10",
}

func defaultProfileRequest(preview DefaultProfilePreviewResult, key string) DefaultProfileApplyRequest {
	return DefaultProfileApplyRequest{
		ConfirmProfileSet: DefaultProfileSetID, PreviewDigest: preview.PreviewDigest,
		Reason: "pin the default AI CLIs", IdempotencyKey: key, Actor: verifiedDeploymentActor(),
	}
}

func defaultProfileRefs(t *testing.T, preview DefaultProfilePreviewResult) map[string][]string {
	t.Helper()
	result := map[string][]string{}
	for _, plan := range preview.Profiles {
		if plan.Profile.ID != DefaultProfileSetID+"-"+plan.OS {
			t.Fatalf("profile %s is for %s", plan.Profile.ID, plan.OS)
		}
		for _, ref := range plan.Profile.Packages {
			result[plan.OS] = append(result[plan.OS], ref.PackageID+"@"+ref.Version)
		}
	}
	return result
}

func TestDefaultProfilesPinTheStandardPackagesThatRunOnEachOS(t *testing.T) {
	service, st, dir, _ := catalogManifestService(t)
	writeDefaultProfileArtifacts(t, dir, defaultProfileTestVersions)
	// 2.0.9 sorts after 2.0.10 as text; the profile must pin the newer release.
	standardfixture.ClaudeCode(t, dir, "2.0.9")

	preview, err := service.PreviewDefaultProfiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	clis := []string{"antigravity@1.2.14", "claude-code@2.0.10", "codex@0.155.1", "grok@1.0.40"}
	want := map[string][]string{
		"linux":   {"antigravity@1.2.14", "bat-server@3.2.10", "claude-code@2.0.10", "codex@0.155.1", "grok@1.0.40"},
		"darwin":  clis,
		"windows": clis,
	}
	got := defaultProfileRefs(t, preview)
	for _, osName := range []string{"linux", "darwin", "windows"} {
		if !slices.Equal(got[osName], want[osName]) {
			t.Errorf("%s profile=%v, want %v", osName, got[osName], want[osName])
		}
	}
	if len(preview.Profiles) != 3 || len(preview.MissingPackages) != 0 || len(preview.Packages) != 5 {
		t.Fatalf("preview=%+v", preview)
	}
	for _, plan := range preview.Profiles {
		if plan.Profile.Revision != 1 || plan.AlreadyPublished {
			t.Errorf("%s revision=%d already=%t", plan.Profile.ID, plan.Profile.Revision, plan.AlreadyPublished)
		}
	}
	for _, item := range preview.Packages {
		if item.AlreadyPublished || len(item.Manifest.Dependencies) != 0 {
			t.Errorf("package %s@%s already=%t dependencies=%v", item.Manifest.ID, item.Manifest.Version,
				item.AlreadyPublished, item.Manifest.Dependencies)
		}
	}

	result, err := service.ApplyDefaultProfiles(t.Context(), defaultProfileRequest(preview, "default-profile-apply"))
	if err != nil || result.Replayed || len(result.Packages) != 5 || len(result.Profiles) != 3 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	for _, osName := range []string{"linux", "darwin", "windows"} {
		record, err := st.MachineProfile(DefaultProfileSetID+"-"+osName, 1)
		if err != nil {
			t.Fatalf("%s: %v", osName, err)
		}
		var refs []string
		for _, ref := range record.Profile.Packages {
			refs = append(refs, ref.PackageID+"@"+ref.Version)
		}
		if !slices.Equal(refs, want[osName]) {
			t.Errorf("published %s=%v", osName, refs)
		}
		var outcome, reason, authSubject string
		if err := st.DB().QueryRow(`SELECT outcome,COALESCE(reason,''),COALESCE(auth_subject,'') FROM audit_log
		 WHERE action=? AND subject=?`, store.AuditMachineProfile, DefaultProfileSetID+"-"+osName+"@1").Scan(
			&outcome, &reason, &authSubject); err != nil {
			t.Fatalf("%s audit: %v", osName, err)
		}
		if outcome != "ok" || reason != "pin the default AI CLIs" || authSubject != verifiedDeploymentActor().AuthSubject {
			t.Errorf("%s audit outcome=%q reason=%q auth=%q", osName, outcome, reason, authSubject)
		}
	}
	for name, version := range defaultProfileTestVersions {
		if _, err := st.CatalogManifest(name, version); err != nil {
			t.Errorf("manifest %s@%s: %v", name, version, err)
		}
	}
	if _, err := st.CatalogManifest("claude-code", "2.0.9"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("older Claude Code was published: %v", err)
	}
}

// The default profiles preview and apply with the manifest a Codex version was
// published with, so a Hub that published Codex before its license was
// corrected can still apply them.
func TestDefaultProfilesKeepPublishedCodexManifest(t *testing.T) {
	service, st, dir, _ := catalogManifestService(t)
	writeDefaultProfileArtifacts(t, dir, defaultProfileTestVersions)
	fresh, err := service.PreviewDefaultProfiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(fresh.Packages, func(item DefaultProfilePackage) bool {
		return item.Manifest.ID == "codex"
	})
	if index < 0 {
		t.Fatal("missing Codex package")
	}
	earlier := fresh.Packages[index].Manifest
	earlier.Source.License = "proprietary"
	published, err := st.PublishCatalogManifest(earlier, "operator:test")
	if err != nil {
		t.Fatal(err)
	}

	preview, err := service.PreviewDefaultProfiles(t.Context())
	if err != nil || preview.PreviewDigest == fresh.PreviewDigest || len(preview.Packages) <= index {
		t.Fatalf("profile preview digest=%s fresh=%s err=%v", preview.PreviewDigest, fresh.PreviewDigest, err)
	}
	item := preview.Packages[index]
	if !item.AlreadyPublished || item.ManifestDigest != published.Digest || item.Manifest.Source.License != "proprietary" {
		t.Fatalf("Codex preview=%+v", item)
	}
	result, err := service.ApplyDefaultProfiles(t.Context(), defaultProfileRequest(preview, "default-profile-published-codex"))
	if err != nil || len(result.Packages) <= index || !result.Packages[index].AlreadyPublished ||
		result.Packages[index].Record.Digest != published.Digest {
		t.Fatalf("profile apply=%+v err=%v", result, err)
	}
}

func TestDefaultProfilesConvergeAndVersionANewerStandardThroughPreview(t *testing.T) {
	service, st, dir, _ := catalogManifestService(t)
	writeDefaultProfileArtifacts(t, dir, defaultProfileTestVersions)
	first, err := service.PreviewDefaultProfiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := defaultProfileRequest(first, "default-profile-converge")
	if _, err := service.ApplyDefaultProfiles(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	// Every replay is audited, but only with the replay prefix: a replay
	// publishes nothing new.
	publishRows := func() int {
		t.Helper()
		var count int
		if err := st.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE COALESCE(detail,'') NOT LIKE ?`,
			store.OperatorIdempotencyReplayPrefix+"%").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	afterApply := publishRows()

	replay, err := service.ApplyDefaultProfiles(t.Context(), request)
	if err != nil || !replay.Replayed || len(replay.Profiles) != 3 || publishRows() != afterApply {
		t.Fatalf("replay=%+v err=%v audit=%d want %d", replay, err, publishRows(), afterApply)
	}
	if profiles, err := st.MachineProfiles(); err != nil || len(profiles) != 3 {
		t.Fatalf("profiles after replay=%d err=%v", len(profiles), err)
	}
	again, err := service.PreviewDefaultProfiles(t.Context())
	if err != nil || again.PreviewDigest != first.PreviewDigest {
		t.Fatalf("second preview digest=%s want %s err=%v", again.PreviewDigest, first.PreviewDigest, err)
	}
	for _, plan := range again.Profiles {
		if plan.Profile.Revision != 1 || !plan.AlreadyPublished {
			t.Errorf("unchanged %s revision=%d already=%t", plan.Profile.ID, plan.Profile.Revision, plan.AlreadyPublished)
		}
	}
	rerun, err := service.ApplyDefaultProfiles(t.Context(), defaultProfileRequest(again, "default-profile-rerun"))
	if err != nil || rerun.Replayed {
		t.Fatalf("rerun=%+v err=%v", rerun, err)
	}
	for _, item := range rerun.Profiles {
		if !item.AlreadyPublished || item.Record.Profile.Revision != 1 {
			t.Errorf("rerun profile=%+v", item)
		}
	}

	standardfixture.ClaudeCode(t, dir, "2.1.0")
	newer, err := service.PreviewDefaultProfiles(t.Context())
	if err != nil || newer.PreviewDigest == first.PreviewDigest {
		t.Fatalf("newer preview=%+v err=%v", newer, err)
	}
	for _, plan := range newer.Profiles {
		if plan.Profile.Revision != 2 || plan.AlreadyPublished ||
			!slices.Contains(plan.Profile.Packages, appcatalog.PackageRef{PackageID: "claude-code", Version: "2.1.0"}) {
			t.Errorf("newer %s=%+v", plan.Profile.ID, plan)
		}
	}
	var rejection *store.OperatorRequestError
	if _, err := service.ApplyDefaultProfiles(t.Context(), defaultProfileRequest(first, "default-profile-stale")); !errors.As(err, &rejection) ||
		rejection.Code != store.OperatorCodeMachineProfilePreviewStale {
		t.Fatalf("stale apply err=%v", err)
	}
	if _, err := st.MachineProfile(DefaultProfileSetID+"-linux", 2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale apply published revision 2: %v", err)
	}
	if _, err := service.ApplyDefaultProfiles(t.Context(), defaultProfileRequest(newer, "default-profile-newer")); err != nil {
		t.Fatal(err)
	}
	for _, osName := range []string{"linux", "darwin", "windows"} {
		if _, err := st.MachineProfile(DefaultProfileSetID+"-"+osName, 2); err != nil {
			t.Errorf("%s revision 2: %v", osName, err)
		}
		if _, err := st.MachineProfile(DefaultProfileSetID+"-"+osName, 1); err != nil {
			t.Errorf("%s revision 1 changed: %v", osName, err)
		}
	}
}

func TestDefaultProfilesNameMissingPackagesAndRefuseApply(t *testing.T) {
	service, st, dir, _ := catalogManifestService(t)
	standardfixture.ClaudeCode(t, dir, "2.0.10")
	standardfixture.Codex(t, dir, "0.155.1")
	preview, err := service.PreviewDefaultProfiles(t.Context())
	if err != nil || !slices.Equal(preview.MissingPackages, []string{"grok", "antigravity", "bat-server"}) ||
		len(preview.Profiles) != 0 || len(preview.Packages) != 2 {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	var rejection *store.OperatorRequestError
	if _, err := service.ApplyDefaultProfiles(t.Context(), defaultProfileRequest(preview, "default-profile-missing")); !errors.As(err, &rejection) ||
		rejection.Code != store.OperatorCodeCatalogArtifactUnavailable {
		t.Fatalf("missing apply err=%v", err)
	}
	wrongConfirm := defaultProfileRequest(preview, "default-profile-confirm")
	wrongConfirm.ConfirmProfileSet = "default-ai-clis-linux"
	if _, err := service.ApplyDefaultProfiles(t.Context(), wrongConfirm); !errors.As(err, &rejection) ||
		rejection.Code != store.OperatorCodeMachineProfileConfirmationMismatch {
		t.Fatalf("confirmation err=%v", err)
	}
	var failed int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action=? AND subject=? AND outcome='failed'`,
		store.AuditMachineProfile, DefaultProfileSetID).Scan(&failed); err != nil || failed != 2 {
		t.Fatalf("failed audit rows=%d err=%v", failed, err)
	}
	profiles, err := st.MachineProfiles()
	if err != nil || len(profiles) != 0 {
		t.Fatalf("profiles=%v err=%v", profiles, err)
	}
}
