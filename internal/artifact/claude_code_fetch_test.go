package artifact

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClaudeCodeFetcherPinsOfficialManifestAndBuildsBundle(t *testing.T) {
	const version = "2.1.278"
	origin := newClaudeCodeTestOrigin(t, version)
	dir := filepath.Join(t.TempDir(), "artifacts")
	fetcher, err := newFetcher(fetcherConfig{
		artifactsDir: dir, registryURL: origin.server.URL, claudeOriginURL: origin.server.URL,
		client: origin.server.Client(), metadataMax: 1 << 20, artifactMax: 1 << 20,
		metadataTimeout: time.Minute, downloadTimeout: time.Minute, allowHTTP: true,
		now: func() time.Time { return time.Date(2026, 9, 21, 16, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := fetcher.PreviewPlan(t.Context(), "claude-code", version)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SourceKind != ArtifactSourceClaudeCode || plan.PolicyVersion != ClaudeCodeFetchPolicyVersion ||
		plan.Name != "claude-code" || plan.Version != version || plan.RegistryOrigin != origin.server.URL ||
		plan.EnginesNode != "" || plan.MaxBytes != DefaultClaudeCodeBundleMaxBytes ||
		plan.SourcePlan == "" || !ValidClaudeCodeSourcePlan(plan.SourcePlan) {
		t.Fatalf("plan=%+v", plan)
	}
	typed, err := decodeClaudeCodeSourcePlan(plan.SourcePlan)
	if err != nil || len(typed.Sources) != 6 || typed.Sources[0].Platform != "linux-x64" ||
		typed.Sources[4].Platform != "win32-x64" || typed.Sources[5].Filename != "claude.exe" {
		t.Fatalf("sources=%+v err=%v", typed.Sources, err)
	}
	record, existed, err := fetcher.FetchExact(t.Context(), plan, "operator:test", nil)
	if err != nil || existed || record.Name != "claude-code" || record.Version != version {
		t.Fatalf("record=%+v existed=%t err=%v", record, existed, err)
	}
	assertClaudeCodeTestBundle(t, filepath.Join(dir, record.SHA256+".tgz"), version)
	_, before := origin.counts()
	cached, existed, err := fetcher.FetchExact(t.Context(), plan, "operator:retry", nil)
	_, after := origin.counts()
	if err != nil || !existed || cached.SHA256 != record.SHA256 || after != before {
		t.Fatalf("cached=%+v existed=%t hits=%d->%d err=%v", cached, existed, before, after, err)
	}
}

func TestClaudeCodeRecordedPlanDigest(t *testing.T) {
	const raw = `{"policy_version":"claude-code-official-bundle:v1","name":"claude-code","version":"1.2.3","source_origin":"https://origin.example",` +
		`"checksum_url":"https://origin.example/claude-code-releases/1.2.3/manifest.json",` +
		`"sources":[` +
		`{"target_os":"linux","target_arch":"amd64","platform":"linux-x64","filename":"claude","sha256":"2bbdbe60b159ec2835ab7bc835bab4b39a37da51c2f8a32d0d7c6c3da0949cc0","size":22},` +
		`{"target_os":"linux","target_arch":"arm64","platform":"linux-arm64","filename":"claude","sha256":"db7aedc6a5ee6a2bf5c0435cc574db38cc8ef7e681c6a7d68d25b74ffd01312e","size":24},` +
		`{"target_os":"darwin","target_arch":"amd64","platform":"darwin-x64","filename":"claude","sha256":"7ae6fc4454d13c802adbe0efc865ca3f805c156e156b32e3454d211ee109e0fe","size":23},` +
		`{"target_os":"darwin","target_arch":"arm64","platform":"darwin-arm64","filename":"claude","sha256":"b53d517c19a1f9036fe4ce8d6d6da8a8f11e00c88d79b3f3c1807d21668db87e","size":25},` +
		`{"target_os":"windows","target_arch":"amd64","platform":"win32-x64","filename":"claude.exe","sha256":"b7b7bf82ff875c5b0c95e7e2ebb6f196a1d0b94ffc0bb4286923a509fa441a44","size":22},` +
		`{"target_os":"windows","target_arch":"arm64","platform":"win32-arm64","filename":"claude.exe","sha256":"9d3ba04c8c5250f31fa1f94d16127a592a06fa837a81899ba89d80a0a27ad234","size":24}],` +
		`"source_identity":"sha512-xtGCIf0VjtECmzgZGsNhwq+1ZFHKbo6GPUkn/vmnvxYHNEIW6Gv+ILc+0mBUEys6OoTPUDjyjhEdDxqkfzYkPg==",` +
		`"source_max_bytes":536870912,"bundle_max_bytes":1073741824,` +
		`"previewed_at":"2026-09-21T16:00:00Z",` +
		`"preview_digest":"sha256:9caf277e613c500ca4f67bef98793910c9faffd53238f1a03872d51370f63f6f"}`
	plan, err := decodeClaudeCodeSourcePlan(raw)
	if err != nil || plan.BundleMaxBytes != EarlierBundleMaxBytes {
		t.Fatalf("recorded budget=%d err=%v", plan.BundleMaxBytes, err)
	}
	fetcher, err := newClaudeCodeFetcher(claudeCodeFetcherConfig{
		artifactsDir: t.TempDir(), originURL: "https://origin.example", allowHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fetcher.validatePlan(plan); err != nil {
		t.Fatal(err)
	}
	assertRecordedBundleWriter(t, plan.bundleWriter(io.Discard))
	plan.BundleMaxBytes = fetcher.bundleMax
	if err := fetcher.validatePlan(plan); !errors.Is(err, ErrInvalidFetchRequest) || !strings.Contains(err.Error(), "plan digest does not match") {
		t.Fatalf("changed budget with recorded digest err=%v", err)
	}
}

func TestClaudeCodeFetcherRejectsIncompleteManifest(t *testing.T) {
	const version = "2.1.278"
	origin := newClaudeCodeTestOrigin(t, version)
	origin.mu.Lock()
	delete(origin.manifest.Platforms, "win32-arm64")
	origin.mu.Unlock()
	fetcher, err := newFetcher(fetcherConfig{
		artifactsDir: filepath.Join(t.TempDir(), "artifacts"), registryURL: origin.server.URL,
		claudeOriginURL: origin.server.URL, client: origin.server.Client(),
		metadataMax: 1 << 20, artifactMax: 1 << 20, allowHTTP: true,
		now: func() time.Time { return time.Date(2026, 9, 21, 16, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fetcher.PreviewPlan(t.Context(), "claude-code", version); !errors.Is(err, ErrMetadataInvalid) {
		t.Fatalf("err=%v", err)
	}
}

func TestClaudeCodeFetcherRejectsBinaryChecksumMismatch(t *testing.T) {
	const version = "2.1.278"
	origin := newClaudeCodeTestOrigin(t, version)
	origin.mu.Lock()
	origin.binaries["linux-x64/claude"] = []byte("tampered-claude")
	origin.mu.Unlock()
	fetcher, err := newFetcher(fetcherConfig{
		artifactsDir: filepath.Join(t.TempDir(), "artifacts"), registryURL: origin.server.URL,
		claudeOriginURL: origin.server.URL, client: origin.server.Client(),
		metadataMax: 1 << 20, artifactMax: 1 << 20, allowHTTP: true,
		now: func() time.Time { return time.Date(2026, 9, 21, 16, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := fetcher.PreviewPlan(t.Context(), "claude-code", version)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := fetcher.FetchExact(t.Context(), plan, "operator:test", nil); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("err=%v", err)
	}
}

type claudeCodeTestOrigin struct {
	server    *httptest.Server
	mu        sync.Mutex
	manifest  claudeCodeOfficialManifest
	binaries  map[string][]byte
	manifestN int
	binaryN   int
}

func newClaudeCodeTestOrigin(t *testing.T, version string) *claudeCodeTestOrigin {
	t.Helper()
	origin := &claudeCodeTestOrigin{
		manifest: claudeCodeOfficialManifest{Version: version, Platforms: map[string]struct {
			Binary   string `json:"binary"`
			Checksum string `json:"checksum"`
			Size     int64  `json:"size"`
		}{}},
		binaries: map[string][]byte{},
	}
	for _, source := range claudeCodeWantedPlatforms() {
		body := []byte("claude-" + source.Platform + "-" + version)
		sum := sha256.Sum256(body)
		origin.binaries[source.Platform+"/"+source.Filename] = body
		origin.manifest.Platforms[source.Platform] = struct {
			Binary   string `json:"binary"`
			Checksum string `json:"checksum"`
			Size     int64  `json:"size"`
		}{Binary: source.Filename, Checksum: hex.EncodeToString(sum[:]), Size: int64(len(body))}
	}
	origin.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin.mu.Lock()
		defer origin.mu.Unlock()
		prefix := "/claude-code-releases/" + version + "/"
		if r.URL.Path == prefix+"manifest.json" {
			origin.manifestN++
			raw, err := json.Marshal(origin.manifest)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
			return
		}
		if !strings.HasPrefix(r.URL.Path, prefix) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, prefix)
		body, ok := origin.binaries[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		origin.binaryN++
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(body)
	}))
	t.Cleanup(origin.server.Close)
	return origin
}

func (o *claudeCodeTestOrigin) counts() (manifests, binaries int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.manifestN, o.binaryN
}

func assertClaudeCodeTestBundle(t *testing.T, path, version string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	want := map[string]string{}
	for _, source := range claudeCodeWantedPlatforms() {
		want["claude-code/"+source.TargetOS+"-"+source.TargetArch+"/bin/"+source.Filename] = "claude-" + source.Platform + "-" + version
	}
	seen := map[string]bool{}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		expected, ok := want[header.Name]
		if !ok {
			continue
		}
		body, err := io.ReadAll(reader)
		if err != nil || string(body) != expected || header.Mode != 0o755 {
			t.Fatalf("entry=%s body=%q mode=%o err=%v", header.Name, body, header.Mode, err)
		}
		seen[header.Name] = true
	}
	if len(seen) != len(want) {
		t.Fatalf("bundle files=%v want=%v", seen, want)
	}
}
