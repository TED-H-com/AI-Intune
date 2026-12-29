package main

// operatorOperationPlanes is the parity ledger of docs/API-SURFACE.md section
// 3. Every operator API operation has one row. A row names the console routes
// that do the same thing and a clawctl-hub command line that sends the
// request, or says in gap why one of them is missing.
// TestEveryOperatorOperationHasAConsoleRouteAndACLICommand proves each claim:
// a console route must be registered and need the same capability as the API
// route, and the command line is run against the real operator routes and
// must send the request.

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

type operationPlanes struct {
	// console lists the console routes that do the same thing.
	console []string
	// cli is a clawctl-hub command line, without the binary name, that sends
	// the request over HTTP. {machine}, {name} and {job} stand for the test
	// fixture's machine ID, its display name and a job on it; {node} for a
	// fetched Node runtime artifact; {fetch-receipt} for the private receipt
	// artifact fetch writes when an answer is lost.
	cli []string
	// setup lists command lines run first, in the same fixture, to make the
	// state the command needs. Their requests are not counted.
	setup [][]string
	// gap says why console or cli is empty. It must be empty when both are set.
	gap string
	// defaultArtifacts puts the Default AI CLIs artifacts in the Store first.
	defaultArtifacts bool
}

// Retry coordinates let a write command send its apply request without a
// preview first. The Hub may refuse them; the test only needs the request.
const (
	parityKey    = "parity-retry-key-0001"
	parityDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	paritySHA    = "0000000000000000000000000000000000000000000000000000000000000000"
	parityID     = "0123456789abcdef0123456789abcdef"
)

const (
	gapDiskOps     = "disk operations have no clawctl-hub command yet; automation uses clawctl-operator"
	gapDiskClean   = "disk cleanup has no clawctl-hub command yet; automation uses clawctl-operator"
	gapCertificate = "certificate monitors have no clawctl-hub command yet; automation uses the operator API"
	gapScript      = "ad hoc catalog scripts run through the operator API and clawctl-operator; the console runs the same scripts on a schedule under Schedules"
	gapSupervision = "a supervision summary for the operator agent; people read the same state on the console pages it summarizes"
)

var (
	parityFindingAckPreview    = []string{"findings", "acknowledge", "--item", "1", "--until", "24h", "--reason", "review", "--preview", "--json"}
	parityFindingAck           = []string{"findings", "acknowledge", "--item", "1", "--until", "{finding-until}", "--reason", "review", "--preview-digest", "{finding-digest}", "--idempotency-key", "{finding-key}", "--confirm"}
	parityFindingReopenPreview = []string{"findings", "reopen", "--item", "1", "--reason", "verify", "--preview", "--json"}
	parityFindingReopen        = []string{"findings", "reopen", "--item", "1", "--reason", "verify", "--preview-digest", "{finding-digest}", "--idempotency-key", "{finding-key}", "--confirm"}
	parityPublishNode          = []string{"catalog", "package", "add", "--artifact", "{node}", "--confirm", "node-runtime@24.21.0", "--reason", "parity"}
	parityPublishProfile       = []string{"catalog", "profile", "publish", "--profile", "parity@1", "--package", "node-runtime@24.21.0",
		"--confirm", "parity@1", "--reason", "parity"}
	paritySaveSchedule = []string{"schedules", "save", "--name", "parity", "--script", "fleet-probe-v1", "--target", "{machine}",
		"--cron", "*/5 * * * *", "--reason", "parity", "--confirm-name", "parity"}
)

var parityAIFileRestore = []string{"ai-policy", "restore", "--machine", "{machine}", "--file", "claude-code/managed-settings", "--confirm", "{machine}"}
var parityAIRolePublish = []string{"ai-role", "publish", "--file", "{ai-draft}", "--confirm", "client"}
var parityAIRoleAssign = []string{"ai-role", "assign", "--machine", "{machine}", "--none", "--confirm", "{machine}"}

var operatorOperationPlanes = map[string]operationPlanes{
	"GET /v1/operator/ai-roles":                  {console: []string{"GET /ai-policy"}, cli: []string{"ai-role", "list"}},
	"GET /v1/operator/ai-roles/{role}":           {console: []string{"GET /ai-policy/roles/{role}"}, cli: []string{"ai-role", "show", "client"}, setup: [][]string{parityAIRolePublish}},
	"POST /v1/operator/ai-file-restores/preview": {console: []string{"POST /machines/{id}/ai-files/{file}/restore/preview"}, cli: parityAIFileRestore},
	"POST /v1/operator/ai-file-restores":         {console: []string{"POST /machines/{id}/ai-files/{file}/restore"}, cli: parityAIFileRestore},
	"GET /v1/operator/ai-file-restores":          {console: []string{"GET /machines/{id}"}, cli: []string{"ai-policy", "restores", "--machine", "{machine}"}},
	"GET /v1/operator/ai-policy":                 {console: []string{"GET /ai-policy", "GET /machines/{id}"}, cli: []string{"ai-policy", "report"}},
	"GET /v1/operator/usage":                     {console: []string{"GET /reports/usage", "GET /reports/usage.csv", "GET /machines/{id}"}, cli: []string{"report", "usage"}},
	"GET /v1/operator/ai-policy/helper-install": {cli: []string{"ai-policy", "helper-install", "--machine", "{machine}"},
		gap: "the Admin-only install command is a section of GET /machines/{id}, a View route"},
	"POST /v1/operator/ai-roles/preview":            {console: []string{"POST /ai-policy/role-preview"}, cli: parityAIRolePublish},
	"POST /v1/operator/ai-roles":                    {console: []string{"POST /ai-policy/roles"}, cli: parityAIRolePublish},
	"POST /v1/operator/ai-role-assignments/preview": {console: []string{"POST /ai-policy/assignment-preview"}, cli: parityAIRoleAssign},
	"POST /v1/operator/ai-role-assignments":         {console: []string{"POST /ai-policy/assignments"}, cli: parityAIRoleAssign},
	// Machines
	"GET /v1/operator/machines": {console: []string{"GET /machines"}, cli: []string{"machines", "list"}},
	"GET /v1/operator/stale-machines": {console: []string{"GET /machines/lifecycle"},
		gap: "automation reads retirement candidates through clawctl-operator; clawctl-hub machine retire-stale works on the stopped Hub's database"},
	"GET /v1/operator/machines/{id}":          {console: []string{"GET /machines/{id}"}, cli: []string{"machines", "show", "{machine}"}},
	"GET /v1/operator/machines/{id}/evidence": {console: []string{"GET /machines/{id}"}, cli: []string{"machines", "evidence", "{machine}"}},
	"GET /v1/operator/machines/{id}/safe": {console: []string{"GET /machines/{id}"},
		gap: "the service-token summary of one machine for automation; clawctl-hub machines show reads the full record"},
	"GET /v1/operator/machines/{id}/actions": {console: []string{"GET /machines/{id}"}, cli: []string{"machine", "actions", "--machine", "{machine}"}},
	"GET /v1/operator/machines/{id}/channel": {console: []string{"GET /machines/{id}"},
		cli: []string{"machine", "channel", "--machine", "{machine}", "--set", "canary", "--confirm-name", "{name}"}},
	"PUT /v1/operator/machines/{id}/channel": {console: []string{"POST /machines/{id}/channel"},
		cli: []string{"machine", "channel", "--machine", "{machine}", "--set", "canary", "--confirm-name", "{name}"}},
	"GET /v1/operator/machines/{id}/assigned-user": {console: []string{"GET /machines/{id}"},
		cli: []string{"machine", "assigned-user", "--machine", "{machine}", "--user", "none", "--confirm-name", "{name}"}},
	"PUT /v1/operator/machines/{id}/assigned-user": {console: []string{"POST /machines/{id}/assigned-user-preview", "POST /machines/{id}/assigned-user"},
		cli: []string{"machine", "assigned-user", "--machine", "{machine}", "--user", "none", "--confirm-name", "{name}"}},
	"POST /v1/operator/machines/{id}/display-name-preview": {console: []string{"POST /machines/{id}/display-name-preview"},
		cli: []string{"machine", "rename", "--machine", "{machine}", "--set", "parity-box", "--preview"}},
	"PUT /v1/operator/machines/{id}/display-name": {console: []string{"POST /machines/{id}/display-name"},
		cli: []string{"machine", "rename", "--machine", "{machine}", "--set", "parity-box", "--reason", "parity", "--confirm-name", "{name}"}},
	"POST /v1/operator/machines/{id}/notes-preview": {console: []string{"POST /machines/{id}/notes-preview"},
		cli: []string{"machine", "notes", "--machine", "{machine}", "--set", "rack 4", "--preview"}},
	"PUT /v1/operator/machines/{id}/notes": {console: []string{"POST /machines/{id}/notes"},
		cli: []string{"machine", "notes", "--machine", "{machine}", "--set", "rack 4", "--reason", "parity", "--confirm-name", "{name}"}},
	"POST /v1/operator/machines/{id}/identity-preview": {console: []string{"POST /machines/{id}/identity-preview"},
		cli: []string{"machine", "identity", "--machine", "{machine}", "--preview"}},
	"PUT /v1/operator/machines/{id}/identity": {console: []string{"POST /machines/{id}/identity"},
		cli: []string{"machine", "identity", "--machine", "{machine}", "--keep", "aaaaaaaaaaaa", "--reason", "parity", "--confirm-name", "{name}", "--idempotency-key", parityKey, "--preview-digest", parityDigest}},
	"GET /v1/operator/machines/{id}/lifecycle": {console: []string{"GET /machines/{id}"}, cli: []string{"machine", "lifecycle", "--machine", "{machine}"}},
	"POST /v1/operator/machines/{id}/lifecycle-preview": {console: []string{"POST /machines/{id}/lifecycle-preview"},
		cli: []string{"machine", "lifecycle", "--machine", "{machine}", "--set", "retired", "--preview"}},
	"PUT /v1/operator/machines/{id}/lifecycle": {console: []string{"POST /machines/{id}/retire", "POST /machines/{id}/unretire"},
		cli: []string{"machine", "lifecycle", "--machine", "{machine}", "--set", "retired", "--reason", "parity", "--confirm-name", "{name}"}},
	"POST /v1/operator/machines/{id}/diagnostic-noop-preview": {console: []string{"POST /machines/{id}/diagnostic-noop-preview"},
		cli: []string{"job", "create", "--kind", "noop", "--machine", "{machine}", "--preview"}},
	"POST /v1/operator/machines/{id}/diagnostic-noop-jobs": {console: []string{"POST /machines/{id}/diagnostic-noop-jobs"},
		cli: []string{"job", "create", "--kind", "noop", "--machine", "{machine}", "--reason", "parity", "--confirm-name", "{name}"}},
	"POST /v1/operator/machines/{id}/device-sync-preview": {console: []string{"POST /machines/{id}/device-sync-preview"},
		cli: []string{"job", "create", "--kind", "device-sync", "--machine", "{machine}", "--preview"}},
	"POST /v1/operator/machines/{id}/device-sync-jobs": {console: []string{"POST /machines/{id}/device-sync-jobs"},
		cli: []string{"job", "create", "--kind", "device-sync", "--machine", "{machine}", "--reason", "parity", "--confirm-name", "{name}"}},
	"POST /v1/operator/machines/{id}/collect-diagnostics-preview": {console: []string{"POST /machines/{id}/collect-diagnostics-preview"},
		cli: []string{"job", "create", "--kind", "collect-diagnostics", "--machine", "{machine}", "--preview"}},
	"POST /v1/operator/machines/{id}/collect-diagnostics-jobs": {console: []string{"POST /machines/{id}/collect-diagnostics-jobs"},
		cli: []string{"job", "create", "--kind", "collect-diagnostics", "--machine", "{machine}", "--reason", "parity", "--confirm-name", "{name}"}},
	"GET /v1/operator/machines/{id}/enrollment-token": {console: []string{"GET /machines/{id}"},
		gap: "clawctl-hub enroll-token revoke --preview reads the fuller revocation preview instead"},
	"POST /v1/operator/machines/{id}/enrollment-token/revocation-preview": {console: []string{"POST /machines/{id}/revoke-token/preview"},
		cli: []string{"enroll-token", "revoke", "--preview", "{machine}"}},
	"POST /v1/operator/machines/{id}/enrollment-token/revocations": {console: []string{"POST /machines/{id}/revoke-token"},
		cli: []string{"enroll-token", "revoke", "--reason", "parity", "--idempotency-key", parityKey, "--preview-digest", parityDigest, "{machine}"}},
	"GET /v1/operator/machines/{id}/credential": {console: []string{"GET /machines/{id}"}, cli: []string{"machine", "credential", "--machine", "{machine}"}},
	"POST /v1/operator/machines/{id}/credential-rotation-preview": {console: []string{"POST /machines/{id}/credential-rotation-preview"},
		cli: []string{"machine", "credential", "--machine", "{machine}", "--rotate", "--preview"}},
	"POST /v1/operator/machines/{id}/credential-rotations": {console: []string{"POST /machines/{id}/credential-rotations"},
		cli: []string{"machine", "credential", "--machine", "{machine}", "--rotate", "--reason", "parity"}},
	"POST /v1/operator/machines/{id}/credential-revocation-preview": {console: []string{"POST /machines/{id}/credential-revocation-preview"},
		cli: []string{"machine", "credential", "--machine", "{machine}", "--revoke", "--preview"}},
	"POST /v1/operator/machines/{id}/credential-revocations": {console: []string{"POST /machines/{id}/credential-revocations"},
		cli: []string{"machine", "credential", "--machine", "{machine}", "--revoke", "--reason", "parity", "--confirm-name", "{name}"}},
	"GET /v1/operator/machines/{id}/data":     {console: []string{"GET /machines/{id}/data"}, cli: []string{"machine", "data", "--machine", "{machine}"}},
	"GET /v1/operator/machines/{id}/timeline": {console: []string{"GET /machines/{id}/timeline"}, cli: []string{"machine", "timeline", "--machine", "{machine}"}},
	"GET /v1/operator/machines/{id}/disks": {console: []string{"GET /machines/{id}/disk"},
		gap: "no clawctl-hub command reads a machine's disks yet; automation uses the operator API"},
	"GET /v1/operator/machines/{id}/oom-kills": {console: []string{"GET /machines/{id}"},
		gap: "no clawctl-hub command reads OOM kills yet; automation uses clawctl-operator"},
	"GET /v1/operator/machines/{id}/readiness": {console: []string{"GET /readiness"},
		cli: []string{"machine", "readiness", "--machine", "{machine}"}},
	"GET /v1/operator/host-profile": {console: []string{"GET /machines/host-profile"},
		gap: "no clawctl-hub command reads the host setup profile yet; automation uses the operator API"},
	"GET /v1/operator/joins": {console: []string{"GET /machines/join"}, cli: []string{"joins"}},

	// Jobs and supervision
	"GET /v1/operator/jobs":                  {console: []string{"GET /jobs"}, cli: []string{"job", "list"}},
	"GET /v1/operator/jobs/{id}":             {console: []string{"GET /jobs/{id}"}, cli: []string{"job", "show", "{job}"}},
	"GET /v1/operator/jobs/{id}/evidence":    {console: []string{"GET /jobs/{id}"}, cli: []string{"job", "evidence", "{job}"}},
	"GET /v1/operator/jobs/{id}/diagnostics": {console: []string{"GET /jobs/{id}/diagnostics"}, cli: []string{"job", "diagnostics", "{job}"}},
	"GET /v1/operator/jobs-summary":          {gap: gapSupervision},
	"GET /v1/operator/approvals-summary":     {gap: gapSupervision},
	"GET /v1/operator/hub-status":            {gap: gapSupervision},

	"GET /v1/operator/findings":                   {console: []string{"GET /attention"}, cli: []string{"findings", "list"}},
	"POST /v1/operator/findings/decision-preview": {console: []string{"POST /attention/decision-preview"}, cli: parityFindingAckPreview},
	"POST /v1/operator/findings/decisions":        {console: []string{"POST /attention/decisions"}, setup: [][]string{parityFindingAckPreview}, cli: parityFindingAck},
	"POST /v1/operator/findings/reopen-preview":   {console: []string{"POST /attention/reopen-preview"}, setup: [][]string{parityFindingAckPreview, parityFindingAck}, cli: parityFindingReopenPreview},
	"POST /v1/operator/findings/reopens":          {console: []string{"POST /attention/reopens"}, setup: [][]string{parityFindingAckPreview, parityFindingAck, parityFindingReopenPreview}, cli: parityFindingReopen},

	"GET /v1/operator/loops": {console: []string{"GET /attention/loops"},
		gap: "no clawctl-hub command lists loop episodes yet; automation uses clawctl-operator"},

	// Apps
	"GET /v1/operator/artifacts":          {console: []string{"GET /apps"}, cli: []string{"artifact", "list"}},
	"GET /v1/operator/artifacts/{sha256}": {console: []string{"GET /apps/artifacts/{id}"}, cli: []string{"artifact", "show", paritySHA}},
	"GET /v1/operator/catalog-manifests":  {console: []string{"GET /apps"}, cli: []string{"catalog", "package", "list"}},
	"POST /v1/operator/catalog-manifests/standard-preview": {console: []string{"POST /apps/store/packages/preview"},
		cli: []string{"catalog", "package", "add", "--artifact", "{node}", "--preview"}},
	"POST /v1/operator/catalog-manifests": {console: []string{"POST /apps/store/packages"}, cli: parityPublishNode},
	"GET /v1/operator/machine-profiles":   {console: []string{"GET /apps"}, cli: []string{"catalog", "profile", "list"}},
	"POST /v1/operator/machine-profiles/preview": {console: []string{"POST /apps/profiles/preview"}, setup: [][]string{parityPublishNode},
		cli: []string{"catalog", "profile", "publish", "--profile", "parity@1", "--package", "node-runtime@24.21.0", "--preview"}},
	"POST /v1/operator/machine-profiles": {console: []string{"POST /apps/profiles"}, setup: [][]string{parityPublishNode}, cli: parityPublishProfile},
	"POST /v1/operator/machine-profiles/default-preview": {console: []string{"POST /apps/profiles/default-preview"},
		cli: []string{"catalog", "profile", "default", "--preview"}},
	"POST /v1/operator/machine-profiles/defaults": {defaultArtifacts: true, console: []string{"POST /apps/profiles/default"},
		cli: []string{"catalog", "profile", "default", "--reason", "parity", "--confirm", "default-ai-clis"}},
	"POST /v1/operator/machines/{id}/profile-assignment-preview": {console: []string{"POST /apps/profile-assignments/preview"},
		setup: [][]string{parityPublishNode, parityPublishProfile},
		cli:   []string{"catalog", "assign", "--machine", "{machine}", "--profile", "parity@1", "--preview"}},
	"POST /v1/operator/machines/{id}/profile-assignments": {console: []string{"POST /apps/profile-assignments"},
		setup: [][]string{parityPublishNode, parityPublishProfile},
		cli:   []string{"catalog", "assign", "--machine", "{machine}", "--profile", "parity@1", "--reason", "parity", "--confirm-name", "{name}"}},
	"POST /v1/operator/packages/{id}/removal-preview": {console: []string{"POST /apps/packages/{id}/removal-preview"},
		cli: []string{"catalog", "remove", "claude-code", "--machine", "{machine}", "--preview"}},
	"POST /v1/operator/packages/{id}/removals": {console: []string{"POST /apps/packages/{id}/removals"},
		cli: []string{"catalog", "remove", "claude-code", "--machine", "{machine}", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest}},
	"POST /v1/operator/artifact-fetches/preview": {console: []string{"POST /apps/artifact-fetches/preview"},
		cli: []string{"artifact", "fetch", "openclaw@1.0.0", "--preview"}},
	"POST /v1/operator/artifact-fetches": {console: []string{"POST /apps/artifact-fetches"},
		cli: []string{"artifact", "fetch", "--recovery-file", "{fetch-receipt}"}},
	"GET /v1/operator/artifact-fetches":      {console: []string{"GET /apps"}, cli: []string{"artifact", "fetch", "list"}},
	"GET /v1/operator/artifact-fetches/{id}": {console: []string{"GET /apps/artifact-fetches/{id}"}, cli: []string{"artifact", "fetch", "show", parityID}},

	// Updates and deployments
	"GET /v1/operator/updates":          {console: []string{"GET /updates"}, cli: []string{"updates"}},
	"GET /v1/operator/deployments":      {console: []string{"GET /deployments"}, cli: []string{"deployment", "list"}},
	"GET /v1/operator/deployments/{id}": {console: []string{"GET /deployments/{id}"}, cli: []string{"deployment", "show", "dep-parity"}},
	"POST /v1/operator/deployments/preview": {console: []string{"POST /deployments/preview"},
		cli: []string{"deployment", "preview", "--channel", "canary", "--version", "1.0.0"}},
	"POST /v1/operator/deployments": {console: []string{"POST /deployments"},
		cli: []string{"deployment", "create", "--channel", "canary", "--version", "1.0.0", "--confirm-channel", "canary", "--confirm-version", "1.0.0", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest}},
	"POST /v1/operator/deployments/expedite-preview": {console: []string{"POST /deployments/expedite-preview"},
		cli: []string{"deployment", "preview", "--channel", "stable", "--version", "1.0.0", "--expedite"}},
	"POST /v1/operator/deployments/expedites": {console: []string{"POST /deployments/expedite"},
		cli: []string{"deployment", "create", "--channel", "stable", "--version", "1.0.0", "--confirm-channel", "stable", "--confirm-version", "1.0.0",
			"--expedite", "--reason", "parity", "--idempotency-key", parityKey, "--preview-digest", parityDigest}},
	"POST /v1/operator/deployments/{id}/continuation-preview": {console: []string{"POST /deployments/{id}/continue-preview"},
		cli: []string{"deployment", "continue", "dep-parity", "--confirm-channel", "canary", "--reason", "parity"}},
	"POST /v1/operator/deployments/{id}/continuations": {console: []string{"POST /deployments/{id}/continue"},
		cli: []string{"deployment", "continue", "dep-parity", "--confirm-channel", "canary", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-control-revision", "1", "--expected-opened-batch", "1"}},
	"POST /v1/operator/deployments/{id}/skip-failed-batch-preview": {console: []string{"POST /deployments/{id}/skip-failed-batch-preview"},
		cli: []string{"deployment", "skip-failed-batch", "dep-parity", "--confirm-channel", "canary", "--reason", "parity"}},
	"POST /v1/operator/deployments/{id}/skip-failed-batches": {console: []string{"POST /deployments/{id}/skip-failed-batch"},
		cli: []string{"deployment", "skip-failed-batch", "dep-parity", "--confirm-channel", "canary", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-control-revision", "1", "--expected-opened-batch", "1"}},
	"POST /v1/operator/deployments/{id}/pause-preview": {console: []string{"POST /deployments/{id}/pause-preview"},
		cli: []string{"deployment", "pause", "dep-parity", "--reason", "parity"}},
	"POST /v1/operator/deployments/{id}/pauses": {console: []string{"POST /deployments/{id}/pause"},
		cli: []string{"deployment", "pause", "dep-parity", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-control-revision", "1", "--expected-opened-batch", "1"}},
	"POST /v1/operator/deployments/{id}/retry-preview": {console: []string{"POST /deployments/{id}/retry-preview"},
		cli: []string{"deployment", "retry", "dep-parity", "--confirm-channel", "canary", "--confirm-version", "1.0.0", "--reason", "parity"}},
	"POST /v1/operator/deployments/{id}/retries": {console: []string{"POST /deployments/{id}/retry"},
		cli: []string{"deployment", "retry", "dep-parity", "--confirm-channel", "canary", "--confirm-version", "1.0.0", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-control-revision", "1", "--expected-opened-batch", "1"}},
	"POST /v1/operator/deployments/{id}/abandonment-preview": {console: []string{"POST /deployments/{id}/abandon-preview"},
		cli: []string{"deployment", "abandon", "dep-parity", "--confirm", "dep-parity", "--reason", "parity"}},
	"POST /v1/operator/deployments/{id}/abandonments": {console: []string{"POST /deployments/{id}/abandon"},
		cli: []string{"deployment", "abandon", "dep-parity", "--confirm", "dep-parity", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-control-revision", "1", "--expected-opened-batch", "1"}},

	// Enrollment
	"POST /v1/operator/enrollment-tokens/preview": {console: []string{"POST /enrollments/preview"}, cli: []string{"enroll-token", "--preview", "parity-new"}},
	"POST /v1/operator/enrollment-tokens":         {console: []string{"POST /enrollments"}, cli: []string{"enroll-token", "--reason", "parity", "parity-new"}},
	"GET /v1/operator/enrollment-limit":           {console: []string{"GET /machines/enrollment"}, cli: []string{"enrollment-limit"}},
	"POST /v1/operator/enrollment-limit/preview": {console: []string{"POST /machines/enrollment/limit-preview"},
		cli: []string{"enrollment-limit", "--set", "5", "--reason", "parity", "--preview"}},
	"POST /v1/operator/enrollment-limit": {console: []string{"POST /machines/enrollment/limits"},
		cli: []string{"enrollment-limit", "--set", "5", "--reason", "parity"}},

	// Reports
	"GET /v1/operator/audit-events":      {console: []string{"GET /audit"}, cli: []string{"audit", "list"}},
	"GET /v1/operator/reports":           {console: []string{"GET /reports"}, cli: []string{"report", "list"}},
	"GET /v1/operator/changes":           {console: []string{"GET /reports/changes"}, cli: []string{"report", "changes"}},
	"GET /v1/operator/enrollment-report": {console: []string{"GET /reports/enrollment"}, cli: []string{"report", "enrollment"}},
	"GET /v1/operator/software-report":   {console: []string{"GET /reports/software"}, cli: []string{"report", "software"}},
	"GET /v1/operator/install-report":    {console: []string{"GET /reports/install"}, cli: []string{"report", "install"}},
	"GET /v1/operator/update-report":     {console: []string{"GET /reports/updates"}, cli: []string{"report", "updates"}},
	"GET /v1/operator/profile-report":    {console: []string{"GET /reports/profile"}, cli: []string{"report", "profile"}},
	"GET /v1/operator/tickets":           {console: []string{"GET /reports/tickets"}, cli: []string{"tickets"}},
	"GET /v1/operator/data-disclosure":   {console: []string{"GET /tenant/data"}, cli: []string{"data"}},
	"GET /v1/operator/daily-report":      {console: []string{"GET /reports/daily"}, cli: []string{"report"}},
	"GET /v1/operator/openapi.json": {console: []string{"GET /tenant/api"},
		gap: "the console page lists the document and links its download; no clawctl-hub command prints it yet"},

	"GET /v1/operator/error-records/summary": {console: []string{"GET /reports/errors"}, cli: []string{"report", "errors", "top"}},
	"GET /v1/operator/error-records/devices": {console: []string{"GET /reports/errors"}, cli: []string{"report", "errors", "devices"}},
	"GET /v1/operator/error-records/limits":  {console: []string{"GET /reports/errors"}, cli: []string{"report", "errors", "limits"}},
	"GET /v1/operator/error-records/records": {console: []string{"GET /reports/errors/records"}, cli: []string{"report", "errors", "show", "--fingerprint", "sample"}},

	// Fleet health
	"GET /v1/operator/fleet-health": {console: []string{"GET /{$}"}, cli: []string{"fleet-health"}},

	// OpenClaw installs
	"GET /v1/operator/openclaw-installs": {console: []string{"GET /apps"}, cli: []string{"openclaw-installs"}},

	// Update rings
	"GET /v1/operator/update-rings":        {console: []string{"GET /updates/rings"}, cli: []string{"rings", "list"}},
	"GET /v1/operator/update-rings/{ring}": {console: []string{"GET /updates/rings/{ring}"}, cli: []string{"rings", "show", "canary"}},
	"POST /v1/operator/update-rings/{ring}/pause-preview": {console: []string{"POST /updates/rings/{ring}/pause-preview"},
		cli: []string{"rings", "pause", "stable", "--reason", "parity", "--preview"}},
	"POST /v1/operator/update-rings/{ring}/pause": {console: []string{"POST /updates/rings/{ring}/pause"},
		cli: []string{"rings", "pause", "stable", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-revision", "1"}},
	"POST /v1/operator/update-rings/{ring}/resume-preview": {console: []string{"POST /updates/rings/{ring}/resume-preview"},
		cli: []string{"rings", "resume", "stable", "--preview"}},
	"POST /v1/operator/update-rings/{ring}/resume": {console: []string{"POST /updates/rings/{ring}/resume"},
		cli: []string{"rings", "resume", "stable",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-revision", "1"}},
	"POST /v1/operator/update-rings/{ring}/soak-preview": {console: []string{"POST /updates/rings/{ring}/soak-preview"},
		cli: []string{"rings", "soak", "stable", "--business-days", "2", "--reason", "parity", "--preview"}},
	"POST /v1/operator/update-rings/{ring}/soak": {console: []string{"POST /updates/rings/{ring}/soak"},
		cli: []string{"rings", "soak", "stable", "--business-days", "2", "--reason", "parity",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-revision", "1"}},

	// Tailnet
	"GET /v1/operator/tailnet": {console: []string{"GET /settings/tailnet"}, cli: []string{"tailnet"}},
	"POST /v1/operator/tailnet/peer-ignore-preview": {console: []string{"POST /settings/tailnet/peer-ignore-preview"},
		cli: []string{"tailnet", "ignore", "--peer-id", "nParity", "--reason", "parity", "--preview"}},
	"PUT /v1/operator/tailnet/peer-ignores/{id}": {console: []string{"POST /settings/tailnet/peer-ignores"},
		cli: []string{"tailnet", "ignore", "--peer-id", "nParity", "--reason", "parity", "--confirm-hostname", "parity-peer",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-revision", "0", "--expires-at", "2027-01-01T00:00:00Z"}},

	// Configuration and compliance
	"GET /v1/operator/settings": {console: []string{"GET /machines/configuration"}, cli: []string{"settings", "list"}},
	"POST /v1/operator/setting-policies/preview": {console: []string{"POST /machines/configuration/policy-preview"},
		cli: []string{"settings", "publish", "--policy", "parity", "--checkin", "5m", "--observation", "10m", "--preview"}},
	"POST /v1/operator/setting-policies": {console: []string{"POST /machines/configuration/policies"},
		cli: []string{"settings", "publish", "--policy", "parity", "--checkin", "5m", "--observation", "10m", "--reason", "parity"}},
	"POST /v1/operator/setting-assignments/preview": {console: []string{"POST /machines/configuration/assignment-preview"},
		cli: []string{"settings", "assign", "--scope", "machine", "--scope-id", "{machine}", "--policy", "parity", "--revision", "1", "--preview"}},
	"POST /v1/operator/setting-assignments": {console: []string{"POST /machines/configuration/assignments"},
		setup: [][]string{{"settings", "publish", "--policy", "parity", "--checkin", "5m", "--observation", "10m", "--reason", "parity"}},
		cli:   []string{"settings", "assign", "--scope", "machine", "--scope-id", "{machine}", "--policy", "parity", "--revision", "1", "--reason", "parity"}},
	"GET /v1/operator/compliance": {console: []string{"GET /machines/compliance"}, cli: []string{"compliance", "list"}},
	"POST /v1/operator/compliance-policies/preview": {console: []string{"POST /machines/compliance/policy-preview"},
		cli: []string{"compliance", "publish", "--policy", "parity", "--checkin-max-age", "1h", "--preview"}},
	"POST /v1/operator/compliance-policies": {console: []string{"POST /machines/compliance/policies"},
		cli: []string{"compliance", "publish", "--policy", "parity", "--checkin-max-age", "1h", "--reason", "parity"}},
	"POST /v1/operator/compliance-assignments/preview": {console: []string{"POST /machines/compliance/assignment-preview"},
		cli: []string{"compliance", "assign", "--scope", "machine", "--scope-id", "{machine}", "--policy", "parity", "--revision", "1", "--preview"}},
	"POST /v1/operator/compliance-assignments": {console: []string{"POST /machines/compliance/assignments"},
		setup: [][]string{{"compliance", "publish", "--policy", "parity", "--checkin-max-age", "1h", "--reason", "parity"}},
		cli:   []string{"compliance", "assign", "--scope", "machine", "--scope-id", "{machine}", "--policy", "parity", "--revision", "1", "--reason", "parity"}},

	// Tenant administration: maintenance, verifiers, offline alerts
	"GET /v1/operator/maintenance/retention": {console: []string{"GET /tenant/maintenance"}, cli: []string{"prune"}},
	"POST /v1/operator/maintenance/retention/prune-preview": {console: []string{"POST /tenant/maintenance/retention/prune-preview"},
		cli: []string{"prune"}},
	"POST /v1/operator/maintenance/retention/prunes": {console: []string{"POST /tenant/maintenance/retention/prunes"},
		cli: []string{"prune", "--apply", "--reason", "parity", "--confirm", "DELETE 0 ROWS",
			"--idempotency-key", parityKey, "--evaluated-at", "2026-09-08T12:00:00Z", "--expected-revision", "0", "--preview-digest", parityDigest,
			"--keep-observations", "720h", "--keep-checkins", "336h", "--keep-occupancy", "9600h"}},
	"POST /v1/operator/maintenance/restore-drill-preview": {console: []string{"POST /tenant/maintenance/restore-drill-preview"},
		cli: []string{"restore-drill", "preview"}},
	"POST /v1/operator/maintenance/restore-drills": {console: []string{"POST /tenant/maintenance/restore-drills"},
		cli: []string{"restore-drill", "run", "--reason", "parity", "--confirm", "VERIFY parity.sqlite", "--idempotency-key", parityKey, "--preview-digest", parityDigest}},
	"GET /v1/operator/maintenance/restore-drills":      {console: []string{"GET /tenant/maintenance"}, cli: []string{"restore-drill", "list"}},
	"GET /v1/operator/maintenance/restore-drills/{id}": {console: []string{"GET /tenant/maintenance/restore-drills/{id}"}, cli: []string{"restore-drill", "show", parityID}},
	"POST /v1/operator/verifiers/preview": {console: []string{"POST /tenant/verifiers/preview"},
		cli: []string{"verifier", "register", "--kind", "fleet_peer_agent", "--name", "parity-peer", "--failure-domain", "{machine}", "--preview"}},
	"POST /v1/operator/verifiers": {console: []string{"POST /tenant/verifiers"},
		cli: []string{"verifier", "register", "--kind", "fleet_peer_agent", "--name", "parity-peer", "--failure-domain", "{machine}", "--reason", "parity"}},
	"GET /v1/operator/verifiers":      {console: []string{"GET /tenant/verifiers"}, cli: []string{"verifier", "list"}},
	"GET /v1/operator/verifiers/{id}": {console: []string{"GET /tenant/verifiers/{id}"}, cli: []string{"verifier", "show", "vrf-parity"}},
	"POST /v1/operator/verifiers/{id}/revocation-preview": {console: []string{"POST /tenant/verifiers/{id}/revocation-preview"},
		cli: []string{"verifier", "revoke", "--preview", "vrf-parity"}},
	"POST /v1/operator/verifiers/{id}/revocations": {console: []string{"POST /tenant/verifiers/{id}/revocations"},
		cli: []string{"verifier", "revoke", "--reason", "parity", "--confirm-name", "parity-peer",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "--expected-revision", "1", "vrf-parity"}},
	"POST /v1/operator/verifiers/{id}/assignment-preview": {console: []string{"POST /jobs/{id}/verifier-assignment-preview"},
		cli: []string{"verifier", "assign", "--job", "{job}", "--preview", "vrf-parity"}},
	"POST /v1/operator/verifiers/{id}/assignments": {console: []string{"POST /jobs/{id}/verifier-assignments"},
		cli: []string{"verifier", "assign", "--job", "{job}", "--reason", "parity", "--confirm-name", "parity-peer",
			"--idempotency-key", parityKey, "--preview-digest", parityDigest, "vrf-parity"}},
	"GET /v1/operator/offline-alert-settings": {console: []string{"GET /tenant/offline-alerts"}, cli: []string{"offline-alerts"}},
	"POST /v1/operator/offline-alert-settings/preview": {console: []string{"POST /tenant/offline-alerts/preview"},
		cli: []string{"offline-alerts", "--set-minutes", "15", "--reason", "parity", "--preview"}},
	"POST /v1/operator/offline-alert-settings": {console: []string{"POST /tenant/offline-alerts/apply"},
		cli: []string{"offline-alerts", "--set-minutes", "15", "--reason", "parity", "--confirm", "OFFLINE ALERTS"}},
	"GET /v1/operator/usage-alerts": {console: []string{"GET /tenant/usage-alerts"}, cli: []string{"usage-alerts"}},
	"POST /v1/operator/usage-alerts/preview": {console: []string{"POST /tenant/usage-alerts/preview"},
		cli: []string{"usage-alerts", "--daily-budget", "15", "--reason", "parity", "--preview"}},
	"POST /v1/operator/usage-alerts": {console: []string{"POST /tenant/usage-alerts/apply"},
		cli: []string{"usage-alerts", "--daily-budget", "15", "--reason", "parity", "--confirm", "USAGE ALERTS"}},

	// Tenant administration: certificates, channels, sign-ins, secrets
	"GET /v1/operator/certificates":             {console: []string{"GET /tenant/certificates"}, gap: gapCertificate},
	"GET /v1/operator/certificates/{id}":        {console: []string{"GET /tenant/certificates"}, gap: gapCertificate},
	"POST /v1/operator/certificates":            {console: []string{"POST /tenant/certificates"}, gap: gapCertificate},
	"PUT /v1/operator/certificates/{id}":        {console: []string{"POST /tenant/certificates"}, gap: gapCertificate},
	"DELETE /v1/operator/certificates/{id}":     {console: []string{"POST /tenant/certificates"}, gap: gapCertificate},
	"POST /v1/operator/certificates/{id}/probe": {console: []string{"POST /tenant/certificates"}, gap: gapCertificate},
	"GET /v1/operator/channels": {console: []string{"GET /channels"},
		gap: "no clawctl-hub command lists notify channels yet; clawctl-hub notify-check tests them on the Hub host"},
	"GET /v1/operator/signins": {console: []string{"GET /signins"}, cli: []string{"signins"}},
	"GET /v1/operator/secrets": {console: []string{"GET /secrets"},
		gap: "no clawctl-hub command lists secret references yet; automation uses the operator API"},

	// Catalog scripts and schedules
	"GET /v1/operator/script-catalog":       {gap: gapScript},
	"POST /v1/operator/script-runs/preview": {gap: gapScript},
	"POST /v1/operator/script-runs":         {gap: gapScript},
	"GET /v1/operator/schedules":            {console: []string{"GET /tenant/schedules"}, cli: []string{"schedules"}},
	"GET /v1/operator/schedules/{id}": {console: []string{"GET /tenant/schedules/{id}"}, setup: [][]string{paritySaveSchedule},
		cli: []string{"schedules", "show", "parity"}},
	"POST /v1/operator/schedules/{operation}/{phase}": {console: []string{"POST /tenant/schedules/preview", "POST /tenant/schedules/apply"},
		cli: paritySaveSchedule},
	"POST /v1/operator/schedules/{id}/run-now": {console: []string{"POST /tenant/schedules/{id}/run-now"}, setup: [][]string{paritySaveSchedule},
		cli: []string{"schedules", "run-now", "parity", "--confirm-name", "parity"}},
	"POST /v1/operator/schedule-jobs/{id}/cancel": {
		gap: "cancelling one scheduled job before an Agent claims it is API only; the scheduler also cancels it at the claim deadline"},

	// Service tokens act on themselves
	"GET /v1/operator/service-tokens/self": {
		gap: "a service token reads itself; people manage tokens under Account > Service tokens"},
	"POST /v1/operator/service-tokens/rotate": {
		gap: "a service token rotates itself with clawctl-operator token rotate; people manage tokens under Account > Service tokens"},

	// Disk operations
	"GET /v1/operator/disk-ops/status/{machine_id}": {console: []string{"GET /machines/{id}/disk"}, gap: gapDiskOps},
	"GET /v1/operator/disk-ops/policies": {
		gap: "the console shows disk policies to admins only (GET /tenant/disk-policies needs admin, this read needs view); no clawctl-hub command yet"},
	"GET /v1/operator/disk-ops/policies/{id}": {
		gap: "the console shows disk policies to admins only (GET /tenant/disk-policies/{id} needs admin, this read needs view); no clawctl-hub command yet"},
	"POST /v1/operator/disk-ops/policies/preview":                {console: []string{"POST /tenant/disk-policies/preview"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/policies":                        {console: []string{"POST /tenant/disk-policies/apply"}, gap: gapDiskOps},
	"GET /v1/operator/disk-ops/approvals":                        {console: []string{"GET /tenant/approvals"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/approvals/{id}/decision/preview": {console: []string{"POST /tenant/approvals/preview"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/approvals/{id}/decision":         {console: []string{"POST /tenant/approvals/apply"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/actions/preview":                 {console: []string{"POST /disk-reports/{id}/actions"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/actions/decide":                  {console: []string{"POST /disk-actions/apply"}, gap: gapDiskOps},
	"GET /v1/operator/disk-ops/reports": {
		gap: "the console opens each disk report from its machine; the report list is for automation through clawctl-operator"},
	"GET /v1/operator/disk-ops/reports/{id}":                   {console: []string{"GET /disk-reports/{id}"}, gap: gapDiskOps},
	"GET /v1/operator/disk-ops/quarantine/{machine_id}":        {console: []string{"GET /machines/{id}/quarantine"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/restores/preview":              {console: []string{"POST /machines/{id}/quarantine/restore"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/restores":                      {console: []string{"POST /machines/{id}/quarantine/restore"}, gap: gapDiskOps},
	"GET /v1/operator/disk-ops/alerts":                         {console: []string{"GET /tenant/disk-alerts"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/alerts/ack/preview":            {console: []string{"POST /tenant/disk-alerts/ack/preview"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/alerts/ack":                    {console: []string{"POST /tenant/disk-alerts/ack"}, gap: gapDiskOps},
	"GET /v1/operator/disk-ops/ownership/{machine_id}/{scope}": {console: []string{"GET /machines/{id}/disk"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/ownership/preview":             {console: []string{"POST /machines/{id}/disk/ownership"}, gap: gapDiskOps},
	"POST /v1/operator/disk-ops/ownership":                     {console: []string{"POST /machines/{id}/disk/ownership"}, gap: gapDiskOps},
	"GET /v1/operator/disk-clean/summaries":                    {console: []string{"GET /tenant/maintenance"}, gap: gapDiskClean},
	"GET /v1/operator/disk-clean/summaries/{id}":               {console: []string{"GET /tenant/maintenance"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/profile-preview":             {console: []string{"POST /tenant/disk-clean/profile-preview"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/profiles":                    {console: []string{"POST /tenant/disk-clean/profiles"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/dry-run-preview":             {console: []string{"POST /tenant/disk-clean/dry-run-preview"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/dry-runs":                    {console: []string{"POST /tenant/disk-clean/dry-runs"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/canary-preview":              {console: []string{"POST /tenant/disk-clean/canary-preview"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/canaries":                    {console: []string{"POST /tenant/disk-clean/canaries"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/continuation-preview":        {console: []string{"POST /tenant/disk-clean/rollouts/{id}/continuation-preview"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/continuations":               {console: []string{"POST /tenant/disk-clean/rollouts/{id}/continuations"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/abandonment-preview":         {console: []string{"POST /tenant/disk-clean/rollouts/{id}/abandonment-preview"}, gap: gapDiskClean},
	"POST /v1/operator/disk-clean/abandonments":                {console: []string{"POST /tenant/disk-clean/rollouts/{id}/abandonments"}, gap: gapDiskClean},
}

// parityCommand picks the run function that main dispatches a command line
// to, and the arguments that function receives.
func parityCommand(argv []string) (func(context.Context, []string, io.Writer, io.Writer) error, []string, error) {
	second := ""
	if len(argv) > 1 {
		second = argv[1]
	}
	switch argv[0] {
	case "findings":
		return runFindingsCommand, argv[1:], nil
	case "machine":
		return runMachineCommand, argv[1:], nil
	case "machines":
		return runMachinesCommand, argv[1:], nil
	case "enroll-token":
		return runEnrollTokenCommand, argv[1:], nil
	case "enrollment-limit":
		return runEnrollmentLimitCommand, argv[1:], nil
	case "audit":
		return runAuditCommand, argv[1:], nil
	case "data":
		return runDataDisclosureCommand, argv[1:], nil
	case "tickets":
		return runTicketsCommand, argv[1:], nil
	case "tailnet":
		return runTailnetCommand, argv[1:], nil
	case "joins":
		return runJoinsCommand, argv[1:], nil
	case "prune":
		return runPruneCommand, argv[1:], nil
	case "restore-drill":
		return runRestoreDrillCommand, argv[1:], nil
	case "catalog":
		return runCatalogCommand, argv[1:], nil
	case "verifier":
		return runVerifierCommand, argv[1:], nil
	case "settings":
		return runSettingsCommand, argv[1:], nil
	case "ai-role", "ai-policy":
		return runAICommand, argv, nil
	case "compliance":
		return runComplianceCommand, argv[1:], nil
	case "updates":
		return runUpdatesCommand, argv[1:], nil
	case "fleet-health":
		return runFleetHealthCommand, argv[1:], nil
	case "openclaw-installs":
		return runOpenClawInstallsCommand, argv[1:], nil
	case "signins":
		return runSigninsCommand, argv[1:], nil
	case "rings":
		return runRingsCommand, argv[1:], nil
	case "schedules":
		return runSchedulesCommand, argv[1:], nil
	case "offline-alerts":
		return func(ctx context.Context, args []string, out, errOut io.Writer) error {
			return runOfflineAlertsCommand(ctx, args, out, errOut, productionMachineCommandDeps())
		}, argv[1:], nil
	case "usage-alerts":
		return func(ctx context.Context, args []string, out, errOut io.Writer) error {
			return runUsageAlertsCommand(ctx, args, out, errOut, productionMachineCommandDeps())
		}, argv[1:], nil
	case "report":
		switch second {
		case "changes":
			return runReportChangesCommand, argv[2:], nil
		case "list":
			return runReportListCommand, argv[2:], nil
		case "enrollment":
			return runEnrollmentReportCommand, argv[2:], nil
		case "software":
			return runSoftwareReportCommand, argv[2:], nil
		case "install":
			return runInstallReportCommand, argv[2:], nil
		case "updates":
			return runUpdateReportCommand, argv[2:], nil
		case "errors":
			return runErrorReportCommand, argv[2:], nil
		case "usage":
			return runUsageReportCommand, argv[2:], nil
		case "profile":
			return runProfileReportCommand, argv[2:], nil
		}
		return runDailyReportCommand, argv[1:], nil
	case "job":
		switch second {
		case "create":
			return runJobCreateCommand, argv[2:], nil
		case "list", "show", "evidence", "diagnostics":
			return runJobReadCommand, argv[1:], nil
		}
	case "deployment":
		switch second {
		case "preview", "list", "show":
			return runDeploymentReadCommand, argv[1:], nil
		case "create", "continue", "skip-failed-batch", "pause", "retry", "abandon":
			return runDeploymentMutationCommand, argv[1:], nil
		}
	case "artifact":
		switch second {
		case "fetch":
			return runArtifactFetchCommand, argv[2:], nil
		case "list", "show":
			return runArtifactReadCommand, argv[1:], nil
		}
	}
	return nil, nil, fmt.Errorf("main does not send %q to an HTTP operator command", strings.Join(argv, " "))
}

// parityProbe runs one row's command line in process against the real
// operator routes of a fresh fixture and returns the route pattern of every
// request it sent. Setup lines run first in the same fixture and are not
// counted. The CLI builds its client with operatorclient.New, which clones
// http.DefaultTransport; the probe swaps that transport so a Tailscale-shaped
// Hub URL reaches the test server. Nothing in the CLI changes for the test.
func parityProbe(t *testing.T, routes *http.ServeMux, row operationPlanes) ([]string, string) {
	t.Helper()
	f := observedOperatorFixture(t)
	// The machine has checked in with jobs on, an Agent that can sync on
	// request and run catalog scripts, and its platform reported, as an
	// enrolled Linux machine would, so previews judge the request itself.
	enabled := true
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: jobsTestNow, AgentVersion: "test",
		BootID: "boot-parity", AgentSeq: 1, AgentStartedAt: jobsTestNow.Add(-time.Hour), JobsEnabled: &enabled,
		DeviceSyncV1: true, CollectDiagnosticsV1: true, ScriptV1: true,
	}, jobsTestNow); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordObservation(f.machine.id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: jobsTestNow,
		Identity: model.Identity{Hostname: "cnode-operator", OS: "Ubuntu 24.04.5 LTS", Kernel: "linux", Arch: "amd64", UnixUser: "example-user"},
	}, jobsTestNow); err != nil {
		t.Fatal(err)
	}
	if len(row.cli) > 0 && row.cli[0] == "findings" {
		for _, at := range []time.Time{jobsTestNow.Add(time.Hour), jobsTestNow.Add(65 * time.Minute)} {
			if err := f.store.ReconcileFleet(at); err != nil {
				t.Fatal(err)
			}
		}
	}
	lines := append(append([][]string(nil), row.setup...), row.cli)
	all := strings.Join(slices.Concat(lines...), " ")
	job := ""
	if strings.Contains(all, "{job}") {
		job = f.newJob(t, strings.Repeat("a", 64))
	}
	node := ""
	if strings.Contains(all, "{node}") {
		node = writeCatalogAPINodeArtifact(t, f.artifactsDir, "24.21.0").SHA256
	}
	if row.defaultArtifacts {
		if err := os.MkdirAll(f.artifactsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeDefaultProfileCLIArtifacts(t, f.artifactsDir)
	}
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := routes.Handler(r)
		mu.Lock()
		sent = append(sent, pattern)
		mu.Unlock()
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	authority := net.JoinHostPort("100.64.0.9", u.Port())
	previous := http.DefaultTransport
	transport := previous.(*http.Transport).Clone()
	dialer := &net.Dialer{}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == authority {
			address = server.Listener.Addr().String()
		}
		return dialer.DialContext(ctx, network, address)
	}
	http.DefaultTransport = transport
	defer func() { http.DefaultTransport = previous }()
	t.Setenv("CLAWCTL_HUB_URL", "http://"+authority)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	// Recovery receipts go to a private state folder of this probe, never the
	// home folder of whoever runs the tests.
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", state)
	receipt := ""
	if strings.Contains(all, "{fetch-receipt}") {
		receipt = writeParityFetchReceipt(t, state, "http://"+authority)
	}

	draft := ""
	if strings.Contains(all, "{ai-draft}") {
		draft = filepath.Join(state, "draft.json")
		if err := os.WriteFile(draft, []byte(`{"schema":"ai-role/v1","role":"client"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if row.cli[0] == "ai-policy" && row.cli[1] == "restore" {
		seedAIFileRestore(t, f)
	}
	if row.cli[0] == "ai-role" && row.cli[1] == "assign" {
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		f.store.ConfigureAIPolicySigner(key)
	}
	replacer := strings.NewReplacer("{ai-draft}", draft, "{machine}", f.machine.id, "{name}", "cnode-operator", "{job}", job,
		"{node}", node, "{fetch-receipt}", receipt)
	var finding findingCLIPreview
	var summary strings.Builder
	for i, line := range lines {
		args := make([]string, len(line))
		for j, arg := range line {
			switch arg {
			case "{finding-digest}":
				args[j] = finding.PreviewDigest
			case "{finding-key}":
				args[j] = finding.IdempotencyKey
			case "{finding-until}":
				if finding.Until == nil {
					return nil, "missing preview deadline"
				}
				args[j] = finding.Until.Format(time.RFC3339)
			default:
				args[j] = replacer.Replace(arg)
			}
		}
		run, rest, err := parityCommand(args)
		if err != nil {
			return nil, err.Error()
		}
		var out strings.Builder
		runErr := run(t.Context(), rest, &out, &out)
		if i < len(lines)-1 {
			if runErr != nil {
				return nil, fmt.Sprintf("setup %q failed: %v %s", strings.Join(line, " "), runErr, out.String())
			}
			if line[0] == "findings" && slices.Contains(line, "--preview") {
				finding = findingCLIPreview{}
				if err := json.Unmarshal([]byte(out.String()), &finding); err != nil || finding.IdempotencyKey == "" || finding.PreviewDigest == "" {
					return nil, "missing findings preview receipt"
				}
			}
			mu.Lock()
			sent = nil
			mu.Unlock()
			continue
		}
		summary.WriteString(out.String())
		if runErr != nil {
			summary.WriteString(" error: " + runErr.Error())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), sent...), summary.String()
}

// writeParityFetchReceipt writes the private receipt that artifact fetch
// leaves when the Hub's answer to a create is lost; replaying it sends the
// create again with the same key.
func writeParityFetchReceipt(t *testing.T, dir, hubURL string) string {
	t.Helper()
	document := artifactFetchRecovery{
		SchemaVersion: artifactFetchRecoverySchemaVersion, Name: "openclaw", Version: "1.0.0", ConfirmVersion: "1.0.0",
		Reason: "parity", IdempotencyKey: parityKey, PreviewDigest: parityDigest, HubURL: hubURL,
	}
	document.RequestDigest = artifactFetchRecoveryRequestDigest(document)
	raw, err := marshalArtifactFetchRecovery(document)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "artifact-fetch-recovery.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEveryOperatorOperationHasAConsoleRouteAndACLICommand(t *testing.T) {
	operations := map[string]operatorRoutePolicy{}
	routes := http.NewServeMux()
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for pattern, policy := range operatorRoutePolicies {
		routes.Handle(pattern, noop)
		if policy.Representation == operatorJSON {
			operations[pattern] = policy
		}
	}
	commands := map[string]bool{}
	for _, command := range hubCommands {
		commands[command.name] = true
	}

	var problems []string
	for pattern := range operations {
		if _, ok := operatorOperationPlanes[pattern]; !ok {
			problems = append(problems, pattern+" has no row in operatorOperationPlanes: name the console route that does the same thing and the clawctl-hub command that sends it, or say in gap why one is missing")
		}
	}
	probes := map[string]operationPlanes{}
	for pattern, row := range operatorOperationPlanes {
		policy, ok := operations[pattern]
		if !ok {
			problems = append(problems, pattern+" is in operatorOperationPlanes but is not an operator API route")
			continue
		}
		switch {
		case (len(row.console) == 0 || len(row.cli) == 0) && strings.TrimSpace(row.gap) == "":
			problems = append(problems, pattern+" is missing a console route or a clawctl-hub command and gap does not say why")
		case len(row.console) > 0 && len(row.cli) > 0 && row.gap != "":
			problems = append(problems, pattern+" has a console route and a clawctl-hub command; remove its gap")
		}
		for _, console := range row.console {
			consolePolicy, ok := operatorRoutePolicies[console]
			switch {
			case !ok || consolePolicy.Representation != operatorHTML:
				problems = append(problems, fmt.Sprintf("%s names %s, which is not a console route", pattern, console))
			case consolePolicy.Permission != policy.Permission:
				problems = append(problems, fmt.Sprintf("%s needs %s but its console route %s needs %s; one operation needs the same capability on every plane",
					pattern, policy.Permission, console, consolePolicy.Permission))
			}
		}
		if len(row.cli) > 0 {
			if !commands[row.cli[0]] {
				problems = append(problems, fmt.Sprintf("%s names clawctl-hub %s, which is not a clawctl-hub command", pattern, row.cli[0]))
				continue
			}
			probes[parityProbeKey(row)] = row
		}
	}

	keys := make([]string, 0, len(probes))
	for key := range probes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	sent := map[string]map[string]bool{}
	summaries := map[string]string{}
	for _, key := range keys {
		patterns, summary := parityProbe(t, routes, probes[key])
		sent[key] = map[string]bool{}
		for _, pattern := range patterns {
			sent[key][pattern] = true
		}
		summaries[key] = fmt.Sprintf("it sent %v; %.300s", patterns, strings.Join(strings.Fields(summary), " "))
	}
	for pattern, row := range operatorOperationPlanes {
		if len(row.cli) == 0 || !commands[row.cli[0]] {
			continue
		}
		key := parityProbeKey(row)
		if !sent[key][pattern] {
			problems = append(problems, fmt.Sprintf("%s: clawctl-hub %s did not send it (%s)", pattern, strings.Join(row.cli, " "), summaries[key]))
		}
	}
	sort.Strings(problems)
	for _, problem := range problems {
		t.Error(problem)
	}
}

// parityProbeKey lets rows that run the same command in the same state share
// one probe.
func parityProbeKey(row operationPlanes) string {
	key := strings.Join(row.cli, "\x00")
	for _, line := range row.setup {
		key += "\x01" + strings.Join(line, "\x00")
	}
	return fmt.Sprintf("%s\x02%v", key, row.defaultArtifacts)
}
