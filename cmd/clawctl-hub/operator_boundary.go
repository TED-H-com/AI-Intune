package main

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/clientip"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/operatorendpoint"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
	"github.com/TED-H-com/AI-Intune/internal/web/terminalassets"
)

// operatorRequestAuthorizer is deliberately narrower than the Tailscale
// client. Tests can exercise the HTTP boundary without talking to the host's
// tailscaled socket; the adapter itself is covered in internal/operatorauth.
type operatorRequestAuthorizer interface {
	Authorize(*http.Request, operatorauth.Permission) (*http.Request, operatorauth.Decision)
}

type operatorRepresentation uint8

const (
	operatorHTML operatorRepresentation = iota + 1
	operatorJSON
	// operatorPlain is the denial body for GET /metrics. A scraper should see
	// text, not an HTML page and not an operator JSON error.
	operatorPlain
)

type operatorRoutePolicy struct {
	Permission     operatorauth.Permission
	Representation operatorRepresentation
	SourceKind     string
	// SecurityProfile chooses the Content-Security-Policy. Representation
	// stays the denial body only; folding the profile into it would make one
	// field choose the error page, the script policy, and any later upgrade.
	// The zero value is not a profile, so a new route cannot gain one by
	// leaving the field out.
	SecurityProfile operatorSecurityProfile
	// ServiceTokenEligible is an explicit automation opt-in; zero means human only.
	ServiceTokenEligible serviceTokenEligibility
}

type serviceTokenEligibility uint8

const (
	serviceIneligible serviceTokenEligibility = iota
	serviceEligible
	serviceEligibleReadScriptsOnly
	serviceEligibleSelf
	serviceEligibleScriptEvidenceOnly
	serviceEligibleOperatorAdmin
)

// Unknown classes fail closed.
func (e serviceTokenEligibility) eligible() bool {
	return e == serviceEligibleOperatorAdmin || e == serviceEligible || e == serviceEligibleReadScriptsOnly || e == serviceEligibleSelf || e == serviceEligibleScriptEvidenceOnly
}

type operatorSecurityProfile uint8

const (
	// operatorSecurityLocked is the policy every operator response used
	// before the terminal document existed: no script and no connection.
	operatorSecurityLocked operatorSecurityProfile = iota + 1
	// operatorSecurityTerminal is legal for the one terminal document. Its
	// script-src names the hashed inline scripts, and its connect-src names
	// the pinned authority. A second route must not claim it.
	operatorSecurityTerminal
)

const (
	operatorTerminalDocumentPattern = "GET /machines/{id}/terminals/{session}"
	operatorTerminalSocketPattern   = "GET /machines/{id}/terminals/{session}/socket"
	// The one unsafe route a view principal may call. It sets only the
	// caller's own navigation-language cookie, and the cross-origin check
	// still refuses a cross-site POST before the handler.
	navigationLanguagePattern = "POST /preferences/navigation-language"
)

func operatorRepresentationValid(pattern string, representation operatorRepresentation) bool {
	switch representation {
	case operatorHTML, operatorJSON:
		return true
	case operatorPlain:
		return pattern == "GET /metrics"
	default:
		return false
	}
}

func operatorSecurityProfileValid(pattern string, profile operatorSecurityProfile) bool {
	switch profile {
	case operatorSecurityLocked:
		return pattern != operatorTerminalDocumentPattern
	case operatorSecurityTerminal:
		return pattern == operatorTerminalDocumentPattern
	default:
		return false
	}
}

type nonOperatorRouteClass uint8

const (
	nonOperatorAgent nonOperatorRouteClass = iota + 1
	nonOperatorHealth
	nonOperatorAccount
	nonOperatorMetrics
	nonOperatorChat
)

type nonOperatorRoutePolicy struct {
	Class nonOperatorRouteClass
}

// nonOperatorRoutePolicies is the other half of the routing security boundary.
// Routes on the root mux bypass human/operator authorization by design, so
// every one must be named here and classified as machine, liveness, or
// public account traffic. In particular, /v1/operator/* can never be classified as
// a machine route.
var nonOperatorRoutePolicies = map[string]nonOperatorRoutePolicy{
	"POST /api/v1/machines/{id}/errors": {nonOperatorAgent},
	"GET /api/v1/errors":                {nonOperatorAgent},
	"GET /api/v1/errors/top":            {nonOperatorAgent},
	"GET /api/v1/errors/limits":         {nonOperatorAgent},
	"GET /join.ps1":                     {nonOperatorAgent},
	"GET /join.sh":                      {nonOperatorAgent},
	"POST /v1/join/start":               {nonOperatorAgent},
	"POST /v1/join/poll":                {nonOperatorAgent},
	"GET /v1/join/bundle/{arch}":        {nonOperatorAgent},
	"GET /v1/ai-policy/helper/{target}": {nonOperatorAgent},
	"POST /v1/channels/{id}/inbound":    {nonOperatorChat},
	"GET /setup":                        {nonOperatorAccount},
	"POST /setup":                       {nonOperatorAccount},
	"GET /login":                        {nonOperatorAccount},
	"POST /login":                       {nonOperatorAccount},
	"POST /logout":                      {nonOperatorAccount},
	"POST /login/mfa":                   {nonOperatorAccount},

	"POST /v1/enrollments":                      {nonOperatorAgent},
	"POST /v1/checkins":                         {nonOperatorAgent},
	"POST /v1/observations:batch":               {nonOperatorAgent},
	"POST /v1/usage/batches":                    {nonOperatorAgent},
	"POST /v1/disk-actions/{job_id}/results":    {nonOperatorAgent},
	"GET /v1/ops-manifests/{id}":                {nonOperatorAgent},
	"POST /v1/disk-reports/{job_id}/chunks":     {nonOperatorAgent},
	"POST /v1/disk-reports/{job_id}/complete":   {nonOperatorAgent},
	"GET /v1/ai-policy/restore-grants/{job_id}": {nonOperatorAgent},
	"GET /v1/jobs/next":                         {nonOperatorAgent},
	"POST /v1/agent/signins":                    {nonOperatorAgent},
	"POST /v1/agent/credential":                 {nonOperatorAgent},
	"GET /v1/agent/readiness":                   {nonOperatorAgent},
	"GET /v1/agent/terminal-link":               {nonOperatorAgent},
	"POST /v1/jobs/{id}/claims":                 {nonOperatorAgent},
	"POST /v1/jobs/{id}/lease:renew":            {nonOperatorAgent},
	"POST /v1/jobs/{id}/events":                 {nonOperatorAgent},
	"POST /v1/jobs/{id}/verifications":          {nonOperatorAgent},
	"POST /v1/verifications":                    {nonOperatorAgent},
	"GET /v1/verification-assignments":          {nonOperatorAgent},
	"POST /v1/jobs/{id}/complete":               {nonOperatorAgent},
	"POST /v1/jobs/{id}/reject":                 {nonOperatorAgent},
	"GET /v1/capabilities":                      {nonOperatorAgent},
	"GET /v1/artifacts/{sha256}":                {nonOperatorAgent},
	"HEAD /v1/artifacts/{sha256}":               {nonOperatorAgent},
	"GET /healthz":                              {nonOperatorHealth},
	"GET /version":                              {nonOperatorHealth},
}

// operatorRoutePolicies is an explicit manifest, not a path-prefix rule.
// A newly registered control route therefore fails closed until somebody
// classifies that exact ServeMux pattern in review.
// Service-token reads expose structured summaries only. Credential retrieval,
// diagnostics, worker error details, and raw report/evidence text are human-only;
// bounded operator text scrubbing does not redact secrets. Script job evidence
// has a dedicated class checked against job kind and catalog mode at use time.
// Lifecycle self/rotate are exceptions for the authenticated token itself.
var operatorRoutePolicies = map[string]operatorRoutePolicy{
	"POST /machines/{id}/execution-policy/preview": {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/execution-policy/apply":   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/disks/approve":            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/disks/cancel":             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/disks":         {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /machines/host-profile":                   {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/host-profile":                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/host-profile":                {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /machines/join":                           {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/join/decide":                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/joins":                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /readiness":                               {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /readiness":                              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/readiness":     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/certificates":                     {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/certificates":                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/certificates":                {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/certificates/{id}":           {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/certificates":               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/certificates/{id}":           {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"DELETE /v1/operator/certificates/{id}":        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/certificates/{id}/probe":    {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},

	"GET /v1/operator/machines/{id}/oom-kills":         {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/service-tokens/self":             {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleSelf},
	"POST /v1/operator/service-tokens/rotate":          {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleSelf},
	"GET /account/service-tokens":                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/service-tokens/create":              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/service-tokens/routes":              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/service-tokens/revoke":              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /account/users":                               {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/users/create":                       {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/users/role":                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/users/disable":                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/users/enable":                       {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/users/email":                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/users/rename":                       {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /account/security":                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/security/totp/begin":                {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/security/totp/confirm":              {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/security/totp/disable":              {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/security/password":                  {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /account/security/recovery-codes/regenerate": {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},

	"GET /metrics":             {operatorauth.View, operatorPlain, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /{$}":                 {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	navigationLanguagePattern:  {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines":            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/enrollment": {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},

	// Blank line: Go 1.24 and Go 1.27 gofmt only agree on this map when the
	// short keys stay in their own alignment group. Do not remove it.
	"POST /machines/enrollment/limit-preview":                             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/enrollment/limits":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /downloads/agent/{arch}":                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/lifecycle":                                             {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/configuration":                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/compliance":                                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /ai-policy":                                                      {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /ai-policy/roles/{role}":                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/diagnostics":                                           {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/{id}":                                                  {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /jobs":                                                           {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /jobs/{id}":                                                      {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /apps":                                                           {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /apps/artifacts/{id}":                                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /apps/artifact-fetches/{id}":                                     {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /deployments":                                                    {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /deployments/{id}":                                               {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /updates":                                                        {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /updates/rings":                                                  {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /updates/rings/{ring}":                                           {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /updates/rings/{ring}/pause-preview":                            {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /updates/rings/{ring}/pause":                                    {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /updates/rings/{ring}/resume-preview":                           {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /updates/rings/{ring}/resume":                                   {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /updates/rings/{ring}/soak-preview":                             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /updates/rings/{ring}/soak":                                     {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/tickets":                                                {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/usage":                                                  {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/tickets.csv":                                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/usage.csv":                                              {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/changes":                                                {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/daily":                                                  {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports":                                                        {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/{id}/timeline":                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/{id}/timeline.csv":                                     {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/{id}/data":                                             {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/{id}/data.csv":                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/data":                                                    {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/api":                                                     {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/network":                                                 {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/enrollment":                                             {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/enrollment.csv":                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/software":                                               {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/software.csv":                                           {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/install":                                                {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/install.csv":                                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/errors":                                                 {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/errors/records":                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/updates":                                                {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/updates.csv":                                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/profile":                                                {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /reports/profile.csv":                                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /signins":                                                        {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/signins":                                            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /signins/notifications":                                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /signins/start":                                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /signins/{session}/code":                                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /signins/{session}/cancel":                                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /channels":                                                       {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/channels":                                           {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /channels/test":                                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /channels/{operation}":                                          {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /secrets/test":                                                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /secrets":                                                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/secrets":                                            {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /audit":                                                          {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /settings/tailnet":                                               {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/maintenance":                                             {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/stale-machines":                                     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/machines":                                           {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/machines/{id}":                                      {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/safe":                                 {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/machines/{id}/evidence":                             {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/jobs":                                               {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/jobs/{id}":                                          {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/jobs/{id}/evidence":                                 {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleScriptEvidenceOnly},
	"GET /v1/operator/deployments":                                        {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/deployments/{id}":                                   {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/artifacts":                                          {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/artifacts/{sha256}":                                 {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/artifact-fetches/preview":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/artifact-fetches":                                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/artifact-fetches":                                   {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/artifact-fetches/{id}":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/updates":                                            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/audit-events":                                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/changes":                                            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/tickets":                                            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/lifecycle":                            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/machines/{id}/identity-preview":                    {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/machines/{id}/identity":                             {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/lifecycle-preview":                   {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/machines/{id}/lifecycle":                            {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/display-name-preview":                {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/machines/{id}/display-name":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/notes-preview":                       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/machines/{id}/notes":                                {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/preview":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/deployments":                                       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/deployments/{id}/continuation-preview":             {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/deployments/{id}/continuations":                    {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/deployments/{id}/retry-preview":                    {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/deployments/{id}/retries":                          {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/deployments/{id}/abandonment-preview":              {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/{id}/abandonments":                     {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/channel":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/machines/{id}/assigned-user":                        {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/machines/{id}/enrollment-token":                     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/diagnostic-noop-preview":             {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/diagnostic-noop-jobs":                {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/device-sync-preview":                 {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/device-sync-jobs":                    {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/collect-diagnostics-preview":         {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/collect-diagnostics-jobs":            {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/jobs/{id}/diagnostics":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/catalog-manifests":                                  {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/catalog-manifests":                                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machine-profiles":                                   {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/machine-profiles":                                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/profile-assignment-preview":          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/machines/{id}/profile-assignments":                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/catalog-manifests/standard-preview":                {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machine-profiles/preview":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machine-profiles/default-preview":                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machine-profiles/defaults":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/packages/{id}/removal-preview":                     {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/packages/{id}/removals":                            {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/tailnet":                                            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/tailnet/peer-ignore-preview":                       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/tailnet/peer-ignores/{id}":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/maintenance/retention":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/maintenance/retention/prune-preview":               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/maintenance/retention/prunes":                      {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/maintenance/restore-drill-preview":                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/maintenance/restore-drills":                        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/maintenance/restore-drills":                         {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/maintenance/restore-drills/{id}":                    {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/verifiers/preview":                                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/verifiers":                                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/verifiers":                                          {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/verifiers/{id}":                                     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/verifiers/{id}/revocation-preview":                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/verifiers/{id}/revocations":                        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/verifiers/{id}/assignment-preview":                 {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/verifiers/{id}/assignments":                        {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/settings":                                           {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/setting-policies/preview":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/setting-policies":                                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/setting-assignments/preview":                       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/setting-assignments":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/ai-roles":                                           {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/ai-roles/{role}":                                    {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/ai-roles/preview":                                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/ai-roles":                                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/ai-role-assignments/preview":                       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/ai-role-assignments":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/ai-files/{file}/restore/preview":                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/ai-files/{file}/restore":                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/ai-file-restores/preview":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/ai-file-restores":                                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/ai-file-restores":                                   {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/ai-policy":                                          {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/usage":                                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/ai-policy/helper-install":                           {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/compliance":                                         {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/compliance-policies/preview":                       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/compliance-policies":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/compliance-assignments/preview":                    {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/compliance-assignments":                            {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/actions":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/reports":                                            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/daily-report":                                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/fleet-health":                                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/openclaw-installs":                                  {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/update-rings":                                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/update-rings/{ring}":                                {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/update-rings/{ring}/pause-preview":                 {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/update-rings/{ring}/pause":                         {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/update-rings/{ring}/resume-preview":                {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/update-rings/{ring}/resume":                        {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/update-rings/{ring}/soak-preview":                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/update-rings/{ring}/soak":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/expedite-preview":                      {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/expedites":                             {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/timeline":                             {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/data-disclosure":                                    {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/openapi.json":                                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/enrollment-report":                                  {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/software-report":                                    {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/install-report":                                     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/error-records/summary":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/error-records/devices":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/error-records/limits":                               {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/error-records/records":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/update-report":                                      {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/profile-report":                                     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/offline-alert-settings":                             {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/offline-alert-settings/preview":                    {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/offline-alert-settings":                            {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/offline-alerts":                                          {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/offline-alerts/preview":                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/offline-alerts/apply":                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/usage-alerts":                                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/usage-alerts/preview":                              {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/usage-alerts":                                      {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/usage-alerts":                                            {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/usage-alerts/preview":                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/usage-alerts/apply":                                     {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/verifiers":                                               {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/verifiers/{id}":                                          {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/verifiers/preview":                                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/verifiers":                                              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/verifiers/{id}/revocation-preview":                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/verifiers/{id}/revocations":                             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/enrollment-limit":                                   {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/enrollment-limit/preview":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/enrollment-limit":                                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/data":                                 {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /machines/{id}/connect":                                         {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/artifact-fetches/preview":                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/artifact-fetches":                                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/store/packages/preview":                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/store/packages":                                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/configuration/policy-preview":                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/configuration/policies":                               {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/configuration/assignment-preview":                     {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/configuration/assignments":                            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/compliance/policy-preview":                            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/compliance/policies":                                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/compliance/assignment-preview":                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/compliance/assignments":                               {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /ai-policy/role-preview":                                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /ai-policy/roles":                                               {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /ai-policy/assignment-preview":                                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /ai-policy/assignments":                                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/profiles/preview":                                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/profiles":                                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/profiles/default-preview":                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/profiles/default":                                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/profile-assignments/preview":                              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/profile-assignments":                                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/preview":                                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments":                                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/expedite-preview":                                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/expedite":                                          {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/continue-preview":                             {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/continue":                                     {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/retry-preview":                                {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/retry":                                        {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/abandon-preview":                              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/abandon":                                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/retire":                                          {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/unretire":                                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/identity-preview":                                {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/identity":                                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/lifecycle-preview":                               {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/diagnostic-noop-preview":                         {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/diagnostic-noop-jobs":                            {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/device-sync-preview":                             {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/device-sync-jobs":                                {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/collect-diagnostics-preview":                     {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/collect-diagnostics-jobs":                        {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /jobs/{id}/diagnostics":                                          {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /enrollments":                                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /enrollments/preview":                                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/revoke-token/preview":                            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/keyed-installer":                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/revoke-token":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/channel":                                         {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/assigned-user":                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/assigned-user-preview":                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/display-name-preview":                            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/display-name":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/notes-preview":                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/notes":                                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/credential-rotation-preview":                     {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/credential-rotations":                            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/credential-revocation-preview":                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/credential-revocations":                          {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/packages/{id}/removal-preview":                            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /apps/packages/{id}/removals":                                   {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /jobs/{id}/verifier-assignment-preview":                         {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /jobs/{id}/verifier-assignments":                                {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /settings/tailnet/peer-ignore-preview":                          {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /settings/tailnet/peer-ignores":                                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/maintenance/retention/prune-preview":                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/maintenance/retention/prunes":                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/maintenance/restore-drills/{id}":                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/maintenance/restore-drill-preview":                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/maintenance/restore-drills":                             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/terminals":                                       {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/machines/{id}/channel":                              {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"PUT /v1/operator/machines/{id}/assigned-user":                        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/enrollment-tokens/preview":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/enrollment-tokens":                                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/machines/{id}/enrollment-token/revocation-preview": {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/enrollment-token/revocations":        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/machines/{id}/credential":                           {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/credential-rotation-preview":         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/credential-rotations":                {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/credential-revocation-preview":       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/machines/{id}/credential-revocations":              {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	operatorTerminalDocumentPattern:                                       {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityTerminal, serviceIneligible},
	operatorTerminalSocketPattern:                                         {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/skip-failed-batch-preview":                    {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/skip-failed-batch":                            {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/{id}/skip-failed-batch-preview":        {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/{id}/skip-failed-batches":              {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/pause-preview":                                {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /deployments/{id}/pause":                                        {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/{id}/pause-preview":                    {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/deployments/{id}/pauses":                           {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/disk-policies":                                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/disk-policies/{id}":                                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-policies/preview":                                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-policies/apply":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/disk-clean":                                              {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/profile-preview":                             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/profiles":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/dry-run-preview":                             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/dry-runs":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/canary-preview":                              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/canaries":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/rollouts/{id}/continuation-preview":          {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/rollouts/{id}/continuations":                 {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/rollouts/{id}/abandonment-preview":           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-clean/rollouts/{id}/abandonments":                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/approvals":                                               {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/approvals/preview":                                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/approvals/apply":                                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/approvals/{id}/decision/preview":          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/approvals/{id}/decision":                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /machines/{id}/disk":                                             {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/disk/actions":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/disk-ops/status/{machine_id}":                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/actions/preview":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/actions/decide":                           {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/disk-ops/quarantine/{machine_id}":                   {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/restores/preview":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/restores":                                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/disk-ops/reports":                                   {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/disk-ops/reports/{id}":                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /disk-reports/{id}/actions":                                     {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /disk-actions/apply":                                            {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /machines/{id}/quarantine":                                       {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/quarantine/restore":                              {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /disk-reports/{id}":                                              {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/disk-ops/policies":                                  {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/disk-ops/policies/{id}":                             {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/policies/preview":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/policies":                                 {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/disk-ops/approvals":                                 {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/disk-clean/summaries":                               {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/disk-clean/summaries/{id}":                          {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/profile-preview":                        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/profiles":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/dry-run-preview":                        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/dry-runs":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/canary-preview":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/canaries":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/continuation-preview":                   {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/continuations":                          {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/abandonment-preview":                    {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-clean/abandonments":                           {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/schedules":                                          {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/schedules/{id}":                                     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/schedules/{operation}/{phase}":                     {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/schedules/{id}/run-now":                            {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"POST /v1/operator/schedule-jobs/{id}/cancel":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleOperatorAdmin},
	"GET /v1/operator/script-catalog":                                     {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/script-runs/preview":                               {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleReadScriptsOnly},
	"POST /v1/operator/script-runs":                                       {operatorauth.Operate, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligibleReadScriptsOnly},
	"GET /attention":                                                      {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /attention/decision-preview":                                    {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /attention/decisions":                                           {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /attention/reopen-preview":                                      {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /attention/reopens":                                             {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /attention/loops":                                                {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /attention/loops":                                               {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/findings":                                           {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"POST /v1/operator/findings/decision-preview":                         {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/findings/decisions":                                {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/findings/reopen-preview":                           {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/findings/reopens":                                  {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"GET /v1/operator/loops":                                              {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/jobs-summary":                                       {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/approvals-summary":                                  {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/hub-status":                                         {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/disk-ops/alerts":                                    {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceEligible},
	"GET /v1/operator/disk-ops/ownership/{machine_id}/{scope}":            {operatorauth.View, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/ownership/preview":                        {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/ownership":                                {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/alerts/ack/preview":                       {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /v1/operator/disk-ops/alerts/ack":                               {operatorauth.Admin, operatorJSON, operator.SourceKindOperatorAPI, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-alerts/ack/preview":                                {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/disk-alerts/ack":                                        {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /checks":                                                         {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /checks/schedules/preview":                                      {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/schedules":                                               {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/schedules/new":                                           {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/schedules/{id}":                                          {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/schedules/{id}/edit":                                     {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/schedules/preview":                                      {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/schedules/apply":                                        {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /tenant/schedules/{id}/run-now":                                 {operatorauth.Operate, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"GET /tenant/disk-alerts":                                             {operatorauth.View, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
	"POST /machines/{id}/disk/ownership":                                  {operatorauth.Admin, operatorHTML, operator.SourceKindWeb, operatorSecurityLocked, serviceIneligible},
}

const (
	csrfDecisionCode                 = "CROSS_ORIGIN_REQUEST"
	operatorAuthorityDecisionCode    = "OPERATOR_AUTHORITY_REQUIRED"
	denialRateLimitedDecisionCode    = "OPERATOR_DENIALS_RATE_LIMITED"
	denialAuditTruncatedDecisionCode = "OPERATOR_DENIAL_AUDIT_TRUNCATED"
	denialLogBurst                   = 12
	denialAuditBurst                 = 12
	denialAuditWindow                = time.Minute
)

type operatorBoundary struct {
	cloud           *cloudBoundaryConfig
	next            *http.ServeMux
	authorizer      operatorRequestAuthorizer
	store           *store.Store
	policies        map[string]operatorRoutePolicy
	authority       string
	csrfNext        http.Handler
	denials         *operatorDenialLimiter
	serviceAttempts *ipLimiter
	clientIP        clientip.Resolver
	signinStepUp    func(http.ResponseWriter, *http.Request, web.StepUp)
}

func newOperatorBoundary(next *http.ServeMux, authorizer operatorRequestAuthorizer,
	st *store.Store, policies map[string]operatorRoutePolicy, authority string, cloud ...cloudBoundaryConfig,
) *operatorBoundary {
	canonicalAuthority, _ := canonicalLiteralAuthority(authority)
	b := &operatorBoundary{
		next: next, authorizer: authorizer, store: st, policies: policies,
		authority: canonicalAuthority, denials: newOperatorDenialLimiter(time.Now), serviceAttempts: newIPLimiter(10, 5),
	}
	if len(cloud) > 0 {
		b.cloud = &cloud[0]
		b.authority = cloud[0].public.Authority()
	}
	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := next.Handler(r)
		policy := policies[pattern]
		// A rejected mutation is not the terminal document. Force the locked
		// policy here so this handler cannot attach the terminal profile to
		// some other route, even if the matched policy claimed it.
		b.writeSecurityHeaders(w, r, operatorSecurityLocked)
		recordUserBoundaryFailure(st, r, "cross-origin request rejected", b.clientIP)
		p, _ := operatorauth.PrincipalFromContext(r.Context())
		if p.AuthMethod != operatorauth.AuthMethodServiceToken {
			b.observeBoundaryDenial(r, pattern, policy, csrfDecisionCode, "cross_origin_mutation")
		}
		writeOperatorBoundaryError(w, r, policy.Representation, http.StatusForbidden, csrfDecisionCode,
			"Cross-origin write refused; submit the form again from a Hub page")
	}))
	b.csrfNext = csrf.Handler(next)
	return b
}

// newHubHTTPHandler keeps the machine plane outside the human/operator auth
// middleware. A machine bearer token can never acquire operator authority, and
// a LocalAPI outage can never stop agents from checking in.
func newHubHTTPHandler(h *hub, ui *web.Server, authorizer operatorRequestAuthorizer,
	authority string, cloud ...cloudBoundaryConfig,
) (http.Handler, error) {
	if canonical, ok := canonicalLiteralAuthority(authority); len(cloud) == 0 && (!ok || canonical != authority) {
		return nil, fmt.Errorf("operator authority %q must be canonical literal-ip:port", authority)
	}
	ui.SetScheduleAdmission(h.admitScheduleMutation)
	root := http.NewServeMux()
	ui.SetJoinClientIP(h.clientIP)
	nonOperatorRegistered := h.machineAndPublicRoutes(root)
	nonOperatorRegistered = append(nonOperatorRegistered, ui.JoinPublicRoutes(root)...)
	nonOperatorRegistered = append(nonOperatorRegistered, ui.InboundRoutes(root)...)
	nonOperatorRegistered = append(nonOperatorRegistered, registerAccountRoutes(root, h.store, ui, authority, h.clientIP, cloud...)...)

	operatorMux := http.NewServeMux()
	operatorRegistered := h.operatorRoutes(operatorMux)
	operatorRegistered = append(operatorRegistered, registerSecurityRoutes(operatorMux, h.store, authority, h.clientIP, cloud...)...)
	operatorRegistered = append(operatorRegistered, ui.Routes(operatorMux)...)
	operatorRegistered = append(operatorRegistered, registerOperatorTerminalSocket(operatorMux, h, authorizer, authority, cloud...))
	if err := validateRouteManifests(nonOperatorRegistered, nonOperatorRoutePolicies,
		operatorRegistered, operatorRoutePolicies); err != nil {
		return nil, err
	}
	policies := make(map[string]operatorRoutePolicy, len(operatorRoutePolicies)+1)
	for pattern, policy := range operatorRoutePolicies {
		policies[pattern] = policy
	}
	if h.pprofEnabled {
		registerPprof(operatorMux, policies)
	}
	boundary := newOperatorBoundary(operatorMux, authorizer, h.store, policies, authority, cloud...)
	boundary.clientIP = h.clientIP
	boundary.signinStepUp = ui.RenderSigninStepUp
	root.Handle("/", boundary)
	return root, nil
}

func validateRouteManifests(nonOperatorRegistered []string,
	nonOperatorPolicies map[string]nonOperatorRoutePolicy,
	operatorRegistered []string, operatorPolicies map[string]operatorRoutePolicy,
) error {
	if err := validateNonOperatorRoutePolicies(nonOperatorRegistered, nonOperatorPolicies); err != nil {
		return err
	}
	if err := validateOperatorRoutePolicies(operatorRegistered, operatorPolicies); err != nil {
		return err
	}
	for pattern := range nonOperatorPolicies {
		if _, overlaps := operatorPolicies[pattern]; overlaps {
			return fmt.Errorf("route %q appears in both operator and non-operator manifests", pattern)
		}
	}
	return nil
}

func validateNonOperatorRoutePolicies(registered []string, policies map[string]nonOperatorRoutePolicy) error {
	seen := make(map[string]struct{}, len(registered))
	for _, pattern := range registered {
		if _, duplicate := seen[pattern]; duplicate {
			return fmt.Errorf("non-operator route %q registered twice", pattern)
		}
		seen[pattern] = struct{}{}
		policy, ok := policies[pattern]
		if !ok {
			return fmt.Errorf("non-operator route %q is missing plane policy", pattern)
		}
		method, path, valid := strings.Cut(pattern, " ")
		if !valid || !validRouteMethod(method) || path == "" {
			return fmt.Errorf("non-operator route %q is not a method/path pattern", pattern)
		}
		switch policy.Class {
		case nonOperatorAgent:
			// Error transport uses machine or scoped read-token authentication.
			if pattern == "POST /api/v1/machines/{id}/errors" || pattern == "GET /api/v1/errors" ||
				pattern == "GET /api/v1/errors/top" || pattern == "GET /api/v1/errors/limits" {
				break
			}
			if pattern == "GET /join.sh" || pattern == "GET /join.ps1" {
				break
			}
			if !strings.HasPrefix(path, "/v1/") {
				return fmt.Errorf("non-operator route %q is not a valid machine-plane path", pattern)
			}
			// The second segment is the plane discriminator. Requiring it to
			// be literal prevents patterns such as /v1/{plane}/... or
			// /v1/{rest...} from also matching /v1/operator/* on the root mux.
			segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
			if len(segments) < 2 || segments[0] != "v1" ||
				!validMachinePlaneDiscriminator(segments[1]) {
				return fmt.Errorf("non-operator route %q machine-plane discriminator must be literal", pattern)
			}
		case nonOperatorChat:
			if pattern != "POST /v1/channels/{id}/inbound" {
				return fmt.Errorf("invalid inbound route %q", pattern)
			}
		case nonOperatorAccount:
			if !isAccountRoute(pattern) {
				return fmt.Errorf("invalid account route %q", pattern)
			}
		case nonOperatorHealth:
			if pattern != "GET /healthz" && pattern != "GET /version" {
				return fmt.Errorf("non-operator health route %q is invalid", pattern)
			}
		case nonOperatorMetrics:
			// /metrics is an operator view route. Keeping the class lets tests
			// prove a public registration is rejected, including aliases.
			return fmt.Errorf("non-operator route %q must not expose /metrics; it requires operator view", pattern)
		default:
			return fmt.Errorf("non-operator route %q plane policy is invalid", pattern)
		}
	}
	for pattern := range policies {
		if _, ok := seen[pattern]; !ok {
			return fmt.Errorf("non-operator plane policy %q has no matching route", pattern)
		}
	}
	return nil
}

func validMachinePlaneDiscriminator(segment string) bool {
	if segment == "" || segment == "operator" {
		return false
	}
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if (c >= 'a' && c <= 'z') || (i > 0 && c >= '0' && c <= '9') ||
			(i > 0 && (c == '-' || c == ':')) {
			continue
		}
		return false
	}
	return true
}

func validRouteMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions,
		http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func validateOperatorRoutePolicies(registered []string, policies map[string]operatorRoutePolicy) error {
	seen := make(map[string]struct{}, len(registered))
	for _, pattern := range registered {
		if _, duplicate := seen[pattern]; duplicate {
			return fmt.Errorf("operator route %q registered twice", pattern)
		}
		seen[pattern] = struct{}{}
		policy, ok := policies[pattern]
		if !ok {
			return fmt.Errorf("operator route %q is missing capability policy", pattern)
		}
		method, path, valid := strings.Cut(pattern, " ")
		if !valid || !validRouteMethod(method) || path == "" {
			return fmt.Errorf("operator route %q is not a supported method/path pattern", pattern)
		}
		if !isSafeMethod(method) && policy.Permission == operatorauth.View && pattern != navigationLanguagePattern && !(pattern == "POST /v1/operator/service-tokens/rotate" && policy.ServiceTokenEligible == serviceEligibleSelf) && !ownAccountSecurityPolicy(pattern, policy) {
			return fmt.Errorf("unsafe operator route %q must not be classified as view", pattern)
		}
		if policy.Permission < operatorauth.View || policy.Permission > operatorauth.Admin ||
			!operatorRepresentationValid(pattern, policy.Representation) ||
			(policy.SourceKind != operator.SourceKindWeb && policy.SourceKind != operator.SourceKindOperatorAPI) ||
			!operatorPolicyAdmissible(pattern, policy) {
			return fmt.Errorf("operator route %q policy is invalid", pattern)
		}
		if policy.SourceKind == operator.SourceKindOperatorAPI {
			if !strings.HasPrefix(path, "/v1/operator/") {
				return fmt.Errorf("operator API route %q must be in /v1/operator/ namespace", pattern)
			}
		}
	}
	for pattern := range policies {
		if _, ok := seen[pattern]; !ok {
			return fmt.Errorf("operator capability policy %q has no matching route", pattern)
		}
	}
	return nil
}

func (b *operatorBoundary) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, pattern := b.next.Handler(r)
	r.Pattern = pattern
	if pattern == "" {
		// No registered control route matched. Preserve ServeMux's canonical
		// 404/405 response; there is no handler here that could mutate state.
		// An unknown path stays on the locked policy.
		b.writeSecurityHeaders(w, r, operatorSecurityLocked)
		b.next.ServeHTTP(w, r)
		return
	}
	policy, ok := b.policies[pattern]
	if !ok || !operatorPolicyAdmissible(pattern, policy) {
		b.writeSecurityHeaders(w, r, operatorSecurityLocked)
		b.observeBoundaryDenial(r, pattern, operatorRoutePolicy{}, string(operatorauth.AuthConfigurationInvalid),
			"operator_route_policy_invalid")
		writeOperatorBoundaryError(w, r, operatorHTML, http.StatusServiceUnavailable,
			string(operatorauth.AuthConfigurationInvalid), "Control plane route unavailable")
		return
	}
	b.writeSecurityHeaders(w, r, policy.SecurityProfile)
	// CrossOriginProtection validates browser provenance, but a browser can call
	// a hostile hostname that DNS-rebinds to the Hub and still truthfully send
	// Sec-Fetch-Site: same-origin. Pinning Host to the configured literal
	// listener authority closes that gap; Host is routing input, never identity.
	if !b.matchesAuthority(r.Host) {
		b.observeBoundaryDenial(r, pattern, policy, operatorAuthorityDecisionCode,
			"HTTP Host does not match the operator authority pinned at startup")
		detail := "Open the Hub at its Tailscale IP and port"
		if b.cloud != nil {
			detail = "Use the Hub public URL"
		}
		writeOperatorBoundaryError(w, r, policy.Representation, http.StatusMisdirectedRequest,
			operatorAuthorityDecisionCode, detail)
		return
	}
	if policy.ServiceTokenEligible == serviceEligibleSelf && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer cst_") {
		b.observeAuthDenial(r, pattern, policy, "UNAUTHENTICATED", "service_token_required", operatorauth.Principal{}, nil)
		writeOperatorBoundaryError(w, r, operatorJSON, 401, "UNAUTHENTICATED", "Service token required")
		return
	}
	if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer cst_") && b.store != nil {
		b.serveServiceToken(w, r, pattern, policy)
		return
	}
	if b.authorizer == nil {
		b.observeAuthDenial(r, pattern, policy, string(operatorauth.AuthConfigurationInvalid),
			"operator_auth_unavailable", operatorauth.Principal{}, nil)
		writeOperatorBoundaryError(w, r, policy.Representation, http.StatusServiceUnavailable,
			string(operatorauth.AuthConfigurationInvalid), "Control plane authentication unavailable")
		return
	}

	if pattern == "POST /v1/operator/script-runs/preview" || pattern == "POST /v1/operator/script-runs" {
		policy.Permission = scriptRequestPermission(r)
	}
	if pattern == "POST /v1/operator/schedules/{operation}/{phase}" || pattern == "POST /v1/operator/schedules/{id}/run-now" {
		policy.Permission = scheduleRequestPermission(r, b.store)
	}
	if pattern == "POST /tenant/schedules/preview" || pattern == "POST /tenant/schedules/apply" || pattern == "POST /tenant/schedules/{id}/run-now" {
		policy.Permission = scheduleWebPermission(r, b.store)
	}
	before := routingOf(r)
	authed, decision := b.authorizer.Authorize(r, policy.Permission)
	if !decision.Allowed || authed == nil {
		cause := decision.Cause()
		if decision.Allowed || authed != nil || !validAuthorizationDenial(decision) {
			cause = fmt.Errorf("operator auth adapter returned contradictory result: pattern=%q allowed=%t request_nil=%t status=%d code=%q",
				pattern, decision.Allowed, authed == nil, decision.HTTPStatus, decision.Code)
			decision = operatorauth.Decision{
				HTTPStatus: http.StatusServiceUnavailable, Code: operatorauth.AuthConfigurationInvalid,
				Detail: operatorAuthAdapterContradictoryDetail,
			}
		}
		if decision.Principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession && decision.Code == operatorauth.CapabilityRequired {
			recordUserBoundaryFailure(b.store, operatorauth.WithPrincipal(r, decision.Principal), "admin capability required", b.clientIP)
		}
		b.observeAuthDenial(r, pattern, policy, string(decision.Code), decision.Detail,
			decision.Principal, cause)
		if decision.Code == operatorauth.Unauthenticated && policy.Representation == operatorHTML && b.authMode() != authModeTailscale && b.store != nil {
			n, err := b.store.CountAccounts()
			if err != nil {
				http.Error(w, "Authentication unavailable", 503)
				return
			}
			target := "/login?next=" + url.QueryEscape(r.URL.RequestURI())
			if n == 0 {
				target = "/setup"
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		writeOperatorBoundaryError(w, r, policy.Representation, decision.HTTPStatus, string(decision.Code), decision.Detail)
		return
	}
	principal, breach := validateAuthorizedResult(before, authed, decision, policy.Permission, b.authMode())
	if breach != "" {
		b.observeAuthDenial(r, pattern, policy, string(operatorauth.AuthConfigurationInvalid),
			string(breach), operatorauth.Principal{}, nil)
		writeOperatorBoundaryError(w, r, policy.Representation, http.StatusServiceUnavailable,
			string(operatorauth.AuthConfigurationInvalid), "Control plane authentication returned an incomplete result")
		return
	}

	if b.cloud != nil && b.cloud.requireMFA && principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession && !isSecurityEnrollmentRoute(pattern) {
		enabled, err := b.store.MFAEnabled(strings.TrimPrefix(principal.StableSubject(), "local-user:"))
		if err != nil {
			recordUserBoundaryFailure(b.store, authed, "MFA verification unavailable", b.clientIP)
			writeOperatorBoundaryError(w, r, policy.Representation, 503, "INTERNAL", "Authentication unavailable")
			return
		}
		if !enabled {
			recordUserBoundaryFailure(b.store, authed, "MFA enrollment required", b.clientIP)
			if policy.Representation == operatorHTML {
				http.Redirect(w, r, "/account/security", 303)
			} else {
				writeOperatorBoundaryError(w, r, policy.Representation, 403, "MFA_ENROLLMENT_REQUIRED", "Enroll an authenticator at /account/security")
			}
			return
		}
	}
	if b.cloud != nil && !b.cloud.requireMFA && principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession {
		authed = web.WithMFAEnforcementDisabled(authed)
	}
	if !b.authorizeActionMFA(w, authed, pattern, policy) {
		return
	}
	b.csrfNext.ServeHTTP(w, authed)
}

func validAuthorizationDenial(decision operatorauth.Decision) bool {
	if decision.Allowed {
		return false
	}
	switch decision.Code {
	case operatorauth.Unauthenticated:
		return decision.HTTPStatus == http.StatusUnauthorized
	case operatorauth.HumanPrincipalRequired, operatorauth.CapabilityRequired:
		return decision.HTTPStatus == http.StatusForbidden
	case operatorauth.AuthSourceUnavailable, operatorauth.AuthConfigurationInvalid:
		return decision.HTTPStatus == http.StatusServiceUnavailable
	default:
		return false
	}
}

// requestRouting 是呼叫 Authorize 之前那一刻的 routing 欄位取值快照。
// http.Request.WithContext 是 shallow copy，adapter 交回來的 request 與
// 原本那份共用同一個 *url.URL，就地改動兩邊會一起變；必須先取值才比得出來。
// principal 是 Tailscale LocalAPI 用 remoteAddr 的 peer 位址 WhoIs 出來的，
// 稽核也把這次動作歸給這個位址；adapter 事後改掉它，等於把判決綁到
// 另一個來源上。
type requestRouting struct {
	method, host, remoteAddr, requestURI             string
	scheme, urlHost, path, rawPath, rawQuery, opaque string
	forceQuery                                       bool
	complete                                         bool
}

// operatorAuthBreach 指名授權 adapter 的成功判決破了哪一條不變式。
// 每個值都是本檔擁有的字面值：稽核列會原樣帶走它，adapter 供應的任何字串
// 都碰不到這條路。空字串代表判決通過。
type operatorAuthBreach string

// adapter 宣稱放行卻沒交回 request、或拒絕判決的 code 與 status 對不上時，
// boundary 用自己的說明覆蓋 adapter 那一份：不能讓一份自相矛盾的判決
// 決定稽核列上寫什麼。
const operatorAuthAdapterContradictoryDetail = "operator auth adapter returned a contradictory decision"

const (
	operatorAuthSuccessRequestIncomplete         operatorAuthBreach = "operator_auth_success_request_incomplete"
	operatorAuthSuccessPrincipalMissing          operatorAuthBreach = "operator_auth_success_principal_missing"
	operatorAuthSuccessDecisionNotAuthorized     operatorAuthBreach = "operator_auth_success_decision_not_authorized"
	operatorAuthSuccessDecisionPrincipalDiffers  operatorAuthBreach = "operator_auth_success_decision_principal_differs"
	operatorAuthSuccessIdentitySubjectEmpty      operatorAuthBreach = "operator_auth_success_identity_subject_empty"
	operatorAuthSuccessIdentityNodeEmpty         operatorAuthBreach = "operator_auth_success_identity_node_empty"
	operatorAuthSuccessIdentityLoginEmpty        operatorAuthBreach = "operator_auth_success_identity_login_empty"
	operatorAuthSuccessIdentityMethodNotLocalAPI operatorAuthBreach = "operator_auth_success_identity_method_not_localapi"
	operatorAuthSuccessPermissionUnclassified    operatorAuthBreach = "operator_auth_success_permission_unclassified"
	operatorAuthSuccessCapabilityNotGranted      operatorAuthBreach = "operator_auth_success_capability_not_granted"
	operatorAuthSuccessCapabilityDiffers         operatorAuthBreach = "operator_auth_success_capability_differs"
	operatorAuthSuccessRoutingChanged            operatorAuthBreach = "operator_auth_success_routing_changed"
	operatorAuthSuccessSourceNotPeer             operatorAuthBreach = "operator_auth_success_source_not_peer"
)

func routingOf(r *http.Request) requestRouting {
	if r == nil || r.URL == nil {
		return requestRouting{}
	}
	return requestRouting{
		method: r.Method, host: r.Host, remoteAddr: r.RemoteAddr, requestURI: r.RequestURI,
		scheme: r.URL.Scheme, urlHost: r.URL.Host, path: r.URL.Path, rawPath: r.URL.RawPath,
		rawQuery: r.URL.RawQuery, opaque: r.URL.Opaque, forceQuery: r.URL.ForceQuery,
		complete: true,
	}
}

func validateAuthorizedResult(before requestRouting, authed *http.Request, decision operatorauth.Decision,
	required operatorauth.Permission, modes ...authMode,
) (operatorauth.Principal, operatorAuthBreach) {
	after := routingOf(authed)
	if !after.complete {
		return operatorauth.Principal{}, operatorAuthSuccessRequestIncomplete
	}
	principal, ok := operatorauth.PrincipalFromContext(authed.Context())
	if !ok {
		return operatorauth.Principal{}, operatorAuthSuccessPrincipalMissing
	}
	if decision.Code != operatorauth.Authorized || decision.HTTPStatus != http.StatusOK {
		return principal, operatorAuthSuccessDecisionNotAuthorized
	}
	if decision.Principal != principal {
		return principal, operatorAuthSuccessDecisionPrincipalDiffers
	}
	if principal.StableSubject() == "" {
		return principal, operatorAuthSuccessIdentitySubjectEmpty
	}
	if principal.NodeStableID == "" {
		return principal, operatorAuthSuccessIdentityNodeEmpty
	}
	if principal.TailnetUserLogin == "" {
		return principal, operatorAuthSuccessIdentityLoginEmpty
	}
	mode := authModeTailscale
	if len(modes) > 0 {
		mode = modes[0]
	}
	allowedMethod := (principal.AuthMethod == operatorauth.AuthMethodLocalAPI && (mode == authModeTailscale || mode == authModeBoth)) || (principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession && (mode == authModeLocal || mode == authModeBoth))
	if !allowedMethod {
		return principal, operatorAuthSuccessIdentityMethodNotLocalAPI
	}
	var expectedCapability string
	switch required {
	case operatorauth.View:
		expectedCapability = principal.GrantedCapabilities.View
	case operatorauth.Operate:
		expectedCapability = principal.GrantedCapabilities.Operate
	case operatorauth.Admin:
		expectedCapability = principal.GrantedCapabilities.Admin
	default:
		return principal, operatorAuthSuccessPermissionUnclassified
	}
	if expectedCapability == "" {
		return principal, operatorAuthSuccessCapabilityNotGranted
	}
	if principal.AuthorizedCapability != expectedCapability {
		return principal, operatorAuthSuccessCapabilityDiffers
	}
	if before != after {
		return principal, operatorAuthSuccessRoutingChanged
	}
	if !principal.MatchesPeer(before.remoteAddr) {
		return principal, operatorAuthSuccessSourceNotPeer
	}
	return principal, ""
}

func canonicalLiteralAuthority(authority string) (string, bool) {
	return operatorendpoint.CanonicalLiteralAuthority(authority)
}

func operatorPolicyAdmissible(pattern string, policy operatorRoutePolicy) bool {
	if (pattern == "GET /v1/operator/service-tokens/self" || pattern == "POST /v1/operator/service-tokens/rotate") && policy.ServiceTokenEligible != serviceEligibleSelf {
		return false
	}

	if policy.ServiceTokenEligible > serviceEligibleOperatorAdmin {
		return false
	}
	if policy.ServiceTokenEligible == serviceEligibleSelf && pattern != "GET /v1/operator/service-tokens/self" && pattern != "POST /v1/operator/service-tokens/rotate" {
		return false
	}
	if policy.ServiceTokenEligible == serviceEligibleReadScriptsOnly &&
		(policy.Permission != operatorauth.Operate || (pattern != "POST /v1/operator/script-runs/preview" && pattern != "POST /v1/operator/script-runs")) {
		return false
	}
	if policy.ServiceTokenEligible == serviceEligibleScriptEvidenceOnly &&
		(pattern != "GET /v1/operator/jobs/{id}/evidence" || policy.Permission != operatorauth.View) {
		return false
	}

	if policy.Permission < operatorauth.View || policy.Permission > operatorauth.Admin {
		return false
	}
	if policy.ServiceTokenEligible == serviceEligibleOperatorAdmin && !operatorauth.OperatorAdminRoute(pattern) {
		return false
	}
	if policy.ServiceTokenEligible.eligible() && ((policy.Permission == operatorauth.Admin && policy.ServiceTokenEligible != serviceEligibleOperatorAdmin) || policy.Representation != operatorJSON || policy.SourceKind != operator.SourceKindOperatorAPI || !strings.Contains(pattern, " /v1/operator/")) {
		return false
	}
	return operatorSecurityProfileValid(pattern, policy.SecurityProfile)
}

// lockedOperatorContentSecurityPolicyWithHashes returns the locked operator
// policy. extraHashes are sha256- source values, without quotes, placed in
// the single script-src directive after the reason and sign-in refresh hashes.
// style-src names only the embedded console stylesheet: pages carry no style
// attributes, so inline styles stay blocked.
func lockedOperatorContentSecurityPolicyWithHashes(extraHashes ...string) string {
	var policy strings.Builder
	policy.WriteString("script-src '")
	policy.WriteString(web.ReasonScriptHash())
	policy.WriteString("' '")
	policy.WriteString(web.SigninRefreshScriptHash())
	policy.WriteByte('\'')
	for _, hash := range extraHashes {
		policy.WriteString(" '")
		policy.WriteString(hash)
		policy.WriteByte('\'')
	}
	policy.WriteString("; default-src 'none'; style-src '")
	policy.WriteString(web.InterfaceStyleHash())
	policy.WriteString("'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	return policy.String()
}

// lockedOperatorContentSecurityPolicy is the policy every non-terminal
// operator response sends. Only fixed audit and sign-in refresh scripts are allowed;
// no outbound connection is permitted.
var lockedOperatorContentSecurityPolicy = lockedOperatorContentSecurityPolicyWithHashes()

// The script hashes are fixed at process start from the embedded bytes. The
// authority is the listener pinned on this boundary, so only the scheme is
// chosen per request.
var terminalDocumentCSPPrefix = "default-src 'none'; script-src '" +
	terminalassets.XTermJSHash + "' '" +
	terminalassets.FitJSHash + "' '" +
	terminalassets.PageJSHash + "'; connect-src "

// The terminal keeps style-src 'unsafe-inline': xterm.js creates <style>
// elements and style attributes at run time (cell sizes, theme, cursor), so
// their text cannot be hashed ahead of time, and a hash next to
// 'unsafe-inline' would make browsers ignore 'unsafe-inline'.
const terminalDocumentCSPSuffix = "; style-src 'unsafe-inline'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

func (b *operatorBoundary) writeSecurityHeaders(w http.ResponseWriter, r *http.Request, profile operatorSecurityProfile) {
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	csp := contentSecurityPolicy(profile, b.authority, r)
	if b.cloud != nil && b.cloud.public.Scheme() == "https" {
		header.Set("Strict-Transport-Security", "max-age=31536000")
	}
	if b.cloud != nil && profile == operatorSecurityTerminal {
		scheme := "ws"
		if b.cloud.public.Scheme() == "https" {
			scheme = "wss"
		}
		authority := b.cloud.public.Authority()
		if b.cloud.mode == authModeBoth && !b.cloud.public.MatchesAuthority(r.Host) {
			if canonical, ok := canonicalLiteralAuthority(r.Host); ok && canonical == b.cloud.tailnetAuthority {
				scheme, authority = "ws", b.cloud.tailnetAuthority
			}
		}
		csp = terminalDocumentCSPPrefix + scheme + "://" + authority + terminalDocumentCSPSuffix
	}
	header.Set("Content-Security-Policy", csp)
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Frame-Options", "DENY")
}

func contentSecurityPolicy(profile operatorSecurityProfile, authority string, r *http.Request) string {
	if profile != operatorSecurityTerminal {
		return lockedOperatorContentSecurityPolicy
	}
	// ListenAndServe accepts plain HTTP, so r.TLS is nil and the page opens
	// ws://. The page script chooses wss:// only when location.protocol is
	// https:. Use the connection's TLS state, not a fixed scheme, so a TLS
	// listener does not keep advertising a ws:// source the page will not open.
	scheme := "ws"
	if r != nil && r.TLS != nil {
		scheme = "wss"
	}
	return terminalDocumentCSPPrefix + scheme + "://" + authority + terminalDocumentCSPSuffix
}

func writeOperatorBoundaryError(w http.ResponseWriter, r *http.Request, representation operatorRepresentation, status int, code, detail string) {
	switch representation {
	case operatorJSON:
		writeErr(w, status, code, detail)
		return
	case operatorPlain:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "%s: %s\n", code, detail)
		return
	}
	web.BoundaryRefusal(w, r, status, code, detail)
}

type operatorDenialLimiter struct {
	mu                    sync.Mutex
	now                   func() time.Time
	windowStart           time.Time
	emittedLogs           int
	persistedUnsafe       int
	suppressedLogs        uint64
	suppressedUnsafeAudit uint64
	lastLogSource         string
	lastUnsafeSource      string
}

type operatorDenialAdmission struct {
	emitLog, persistUnsafe           bool
	auditTruncated                   bool
	truncatedAt                      time.Time
	windowStart, windowEnd           time.Time
	suppressedLogs, suppressedUnsafe uint64
	lastLogSource                    string
	lastUnsafeSource                 string
}

func newOperatorDenialLimiter(now func() time.Time) *operatorDenialLimiter {
	if now == nil {
		now = time.Now
	}
	return &operatorDenialLimiter{now: now}
}

// admit is global to the Hub process rather than keyed by caller-controlled
// path/source. Fixed cardinality matters here: otherwise an attacker can evade
// the limiter by rotating wildcard path values or source ports.
func (l *operatorDenialLimiter) admit(unsafe bool, source string) operatorDenialAdmission {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	result := operatorDenialAdmission{}
	if l.windowStart.IsZero() {
		l.windowStart = now
	} else if now.Before(l.windowStart) || now.Sub(l.windowStart) >= denialAuditWindow {
		result.windowStart, result.windowEnd = l.windowStart, now
		result.suppressedLogs = l.suppressedLogs
		result.suppressedUnsafe = l.suppressedUnsafeAudit
		result.lastLogSource = l.lastLogSource
		result.lastUnsafeSource = l.lastUnsafeSource
		l.windowStart, l.emittedLogs, l.persistedUnsafe = now, 0, 0
		l.suppressedLogs, l.suppressedUnsafeAudit = 0, 0
		l.lastLogSource, l.lastUnsafeSource = "", ""
	}
	if l.emittedLogs < denialLogBurst {
		l.emittedLogs++
		result.emitLog = true
	} else {
		l.suppressedLogs++
		l.lastLogSource = source
	}
	if unsafe {
		if l.persistedUnsafe < denialAuditBurst {
			l.persistedUnsafe++
			result.persistUnsafe = true
		} else {
			if l.suppressedUnsafeAudit == 0 {
				result.auditTruncated = true
				result.truncatedAt = now
			}
			l.suppressedUnsafeAudit++
			l.lastUnsafeSource = source
		}
	}
	return result
}

func (b *operatorBoundary) observeBoundaryDenial(r *http.Request, pattern string,
	policy operatorRoutePolicy, boundaryDecision, detail string,
) {
	principal, _ := operatorauth.PrincipalFromContext(r.Context())
	authDecision := ""
	if principal.StableSubject() != "" {
		authDecision = string(operatorauth.Authorized)
	}
	b.observeDenial(r, pattern, policy, authDecision, boundaryDecision, detail, principal, nil)
}

func (b *operatorBoundary) observeAuthDenial(r *http.Request, pattern string,
	policy operatorRoutePolicy, authDecision, detail string, principal operatorauth.Principal,
	cause error,
) {
	b.observeDenial(r, pattern, policy, authDecision, "", detail, principal, cause)
}

func (b *operatorBoundary) observeDenial(r *http.Request, pattern string,
	policy operatorRoutePolicy, authDecision, boundaryDecision, detail string,
	principal operatorauth.Principal, cause error,
) {
	unsafe := !isSafeMethod(r.Method)
	source := principal.SourceAddr
	if source == "" {
		source = b.clientIP.Resolve(r)
	}
	admission := b.denials.admit(unsafe, source)
	if admission.suppressedLogs != 0 || admission.suppressedUnsafe != 0 {
		log.Printf("⚠ operator denial rate limit: window=%s..%s suppressed_logs=%d suppressed_unsafe_audit=%d last_log_source=%q last_unsafe_source=%q",
			admission.windowStart.UTC().Format(time.RFC3339), admission.windowEnd.UTC().Format(time.RFC3339),
			admission.suppressedLogs, admission.suppressedUnsafe,
			boundedLogValue(admission.lastLogSource), boundedLogValue(admission.lastUnsafeSource))
		if admission.suppressedUnsafe != 0 {
			b.persistSuppressedDenials(admission)
		}
	}
	if admission.emitLog {
		log.Printf("operator request denied method=%q path=%q host=%q source=%q auth=%q boundary=%q detail=%q cause=%q audit_admitted=%t audit_store_available=%t",
			boundedLogValue(r.Method), boundedLogValue(requestPath(r)), boundedLogValue(r.Host),
			boundedLogValue(source), boundedLogValue(authDecision), boundedLogValue(boundaryDecision),
			boundedLogValue(detail), boundedLogValue(errorText(cause)), admission.persistUnsafe, b.store != nil)
	}
	if admission.persistUnsafe {
		b.persistDenial(r, pattern, policy, authDecision, boundaryDecision, detail, principal)
	}
	if admission.auditTruncated {
		b.persistDenialAuditTruncated(admission, source)
	}
}

func (b *operatorBoundary) persistDenial(r *http.Request, pattern string,
	policy operatorRoutePolicy, authDecision, boundaryDecision, detail string,
	principal operatorauth.Principal,
) {
	if b.store == nil {
		return
	}
	sourceAddr := principal.SourceAddr
	if sourceAddr == "" {
		sourceAddr = b.clientIP.Resolve(r)
	}
	required := policy.Permission.String()
	if policy.Permission < operatorauth.View || policy.Permission > operatorauth.Admin {
		required = "unclassified"
	}
	sourceKind := policy.SourceKind
	if sourceKind == "" {
		sourceKind = "unclassified"
	}
	machineID, subject := b.denialSubject(r)
	decision := authDecision
	if decision == "" {
		decision = boundaryDecision
	}
	entry := store.AuditEntry{
		Action: store.AuditOperatorDenied, MachineID: machineID, Subject: subject,
		SourceAddr: sourceAddr, WhoNode: principal.DeviceName, WhoUser: principal.TailnetUserLogin,
		UserAgent: r.UserAgent(), AuthSubject: principal.StableSubject(),
		AuthNodeID: principal.NodeStableID, AuthCapability: principal.AuthorizedCapability,
		AuthMethod: principal.AuthMethod, AuthDecision: authDecision,
		BoundaryDecision: boundaryDecision, SourceKind: sourceKind,
		OK: false,
		Detail: store.OperatorBoundaryDenialPrefix + "code=" + decision + "; required=" + required +
			"; pattern=" + pattern + "; " + detail,
	}
	if err := b.store.RecordOperatorDenial(entry); err != nil {
		log.Printf("⚠ failed to write operator boundary denial audit auth=%s boundary=%s pattern=%q: %v",
			authDecision, boundaryDecision, pattern, err)
	}
}

func (b *operatorBoundary) persistSuppressedDenials(admission operatorDenialAdmission) {
	if b.store == nil {
		return
	}
	entry := store.AuditEntry{
		At: admission.windowEnd, Action: store.AuditOperatorDenied,
		Subject: "operator denial rate limiter", SourceAddr: admission.lastUnsafeSource,
		BoundaryDecision: denialRateLimitedDecisionCode, SourceKind: "operator-boundary-summary",
		OK: false,
		Detail: fmt.Sprintf("%scode=%s; suppressed_logs=%d; suppressed_unsafe_audit=%d; window=%s..%s",
			store.OperatorBoundaryDenialPrefix, denialRateLimitedDecisionCode,
			admission.suppressedLogs, admission.suppressedUnsafe,
			admission.windowStart.UTC().Format(time.RFC3339), admission.windowEnd.UTC().Format(time.RFC3339)),
	}
	if err := b.store.RecordOperatorDenial(entry); err != nil {
		log.Printf("⚠ failed to write operator denial rate-limit summary to audit: %v", err)
	}
}

func (b *operatorBoundary) persistDenialAuditTruncated(admission operatorDenialAdmission, source string) {
	if b.store == nil {
		return
	}
	entry := store.AuditEntry{
		At: admission.truncatedAt, Action: store.AuditOperatorDenied,
		Subject: "operator denial rate limiter", SourceAddr: source,
		BoundaryDecision: denialAuditTruncatedDecisionCode, SourceKind: "operator-boundary-summary",
		OK: false,
		Detail: store.OperatorBoundaryDenialPrefix + "code=" + denialAuditTruncatedDecisionCode +
			"; per-request audit of write denials reached the limit for this window; later denials of this kind are not listed",
	}
	if err := b.store.RecordOperatorDenial(entry); err != nil {
		log.Printf("⚠ failed to write operator denial audit-truncated marker to audit: %v", err)
	}
}

func requestPath(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	return r.URL.Path
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func boundedLogValue(value string) string {
	const maxRunes = 240
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "…(truncated)"
}

func (b *operatorBoundary) denialSubject(r *http.Request) (machineID, subject string) {
	subject = r.Method + " " + r.URL.Path
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	candidate := ""
	switch {
	case len(parts) >= 2 && parts[0] == "machines":
		candidate = parts[1]
	case len(parts) >= 4 && parts[0] == "v1" && parts[1] == "operator" && parts[2] == "machines":
		candidate = parts[3]
	}
	if candidate == "" || len(candidate) > 128 || b.store == nil {
		return "", subject
	}
	machine, err := b.store.GetMachine(candidate)
	if err != nil {
		return "", subject
	}
	return machine.MachineID, machine.DisplayName
}

func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func (b *operatorBoundary) matchesAuthority(host string) bool {
	if b.cloud != nil {
		return b.cloud.matches(host)
	}
	canonical, ok := canonicalLiteralAuthority(host)
	return ok && canonical == b.authority
}

func (b *operatorBoundary) authMode() authMode {
	if b.cloud != nil {
		return b.cloud.mode
	}
	return authModeTailscale
}

// ownAccountSecurityPolicy reports whether an unsafe route may stay at View
// because it only changes the signed-in local account's own password,
// authenticator or recovery codes. Every role needs these, so a new viewer can
// finish forced MFA enrollment; the handler acts on the session's own account
// and answers 404 to anything but a local account session.
func ownAccountSecurityPolicy(pattern string, policy operatorRoutePolicy) bool {
	if policy.Representation != operatorHTML || policy.SourceKind != operator.SourceKindWeb || policy.ServiceTokenEligible != serviceIneligible {
		return false
	}
	switch pattern {
	case "POST /account/security/totp/begin", "POST /account/security/totp/confirm", "POST /account/security/totp/disable",
		"POST /account/security/password", "POST /account/security/recovery-codes/regenerate":
		return true
	default:
		return false
	}
}

func isSecurityEnrollmentRoute(pattern string) bool {
	switch pattern {
	case "GET /account/security", "POST /account/security/totp/begin", "POST /account/security/totp/confirm":
		return true
	default:
		return false
	}
}
