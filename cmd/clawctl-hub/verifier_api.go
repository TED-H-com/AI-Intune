package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// verifierAuthed is the third producer plane's middleware. It resolves a
// verifier bearer and nothing else: a machine bearer presented here fails, and
// a verifier bearer presented to h.authed fails, because the two credential
// namespaces are separate tables with separate hashes.
//
// ⚠ Every authentication failure returns one opaque message. Never reveal
// whether a credential is unknown, revoked, or belongs to the other plane.
func (h *hub) verifierAuthed(next func(w http.ResponseWriter, r *http.Request, verifier store.Verifier)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" {
			writeErr(w, http.StatusUnauthorized, model.ErrUnauthorized, "missing bearer token")
			return
		}
		verifier, err := h.store.AuthenticateVerifier(token)
		if err != nil {
			// ⚠ 不要透露憑證不存在、已撤銷，或屬於另一個 plane。
			if errors.Is(err, store.ErrUnauthorized) {
				writeErr(w, http.StatusUnauthorized, model.ErrUnauthorized, "invalid token")
				return
			}
			h.finishStoreError(w, "authenticate verifier", "", "internal error", err)
			return
		}
		next(w, r, verifier)
	}
}

func (h *hub) handleIndependentVerification(w http.ResponseWriter, r *http.Request, verifier store.Verifier) {
	var req model.IndependentVerificationRequest
	if !decodeJobRequest(w, r, &req) {
		return
	}
	if req.SchemaVersion != model.IndependentVerificationSchemaVersion {
		writeErr(w, http.StatusBadRequest, model.ErrBadSchemaVersion,
			"this Hub accepts only schema_version=2 and received another version; upgrade the verifier")
		return
	}
	err := h.store.RecordIndependentVerification(store.IndependentVerificationRequest{
		VerifierID: verifier.VerifierID, JobID: req.JobID, RuleID: req.RuleID,
		Command: req.Command, ExitCode: req.ExitCode, StdoutExcerpt: req.StdoutExcerpt,
		StderrExcerpt: req.StderrExcerpt, ObservedDigest: req.ObservedDigest,
		ObservedVersion: req.ObservedVersion,
		Passed:          req.Passed, VerifiedAt: req.VerifiedAt,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidJobEvidence):
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST",
				"rule_id, command, output size, observed_digest, observed_version or verified_at is invalid")
		case errors.Is(err, store.ErrJobNotFound):
			writeErr(w, http.StatusNotFound, "JOB_NOT_FOUND", "job not found")
		case errors.Is(err, store.ErrVerifierNotEligible):
			// The failure domain matching the job's machine is the whole point of
			// this plane, so the caller is told which condition it failed.
			writeErr(w, http.StatusForbidden, "VERIFIER_NOT_ELIGIBLE",
				"this verifier shares a failure domain with the job's machine, or its credential is revoked")
		default:
			h.writeStoreError(w, "record independent verification evidence", "", err)
		}
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// handleVerificationAssignments hands back only what this credential was
// explicitly given. There is no filter parameter and no listing of eligible
// work: eligibility under the separation rule covers the whole fleet minus one
// machine, and that is precisely the enumeration this plane must not offer.
func (h *hub) handleVerificationAssignments(w http.ResponseWriter, r *http.Request, verifier store.Verifier) {
	var req struct{}
	if !decodeJobRequest(w, r, &req) {
		return
	}
	assignments, err := h.store.PendingVerificationAssignments(verifier.VerifierID)
	if err != nil {
		h.writeStoreError(w, "read jobs awaiting verification", "", err)
		return
	}
	items := make([]model.VerificationAssignment, 0, len(assignments))
	for _, assignment := range assignments {
		items = append(items, model.VerificationAssignment{
			AssignmentID: assignment.AssignmentID, JobID: assignment.JobID,
			MachineID: assignment.MachineID, MachineName: assignment.MachineName,
			AssignedAt: assignment.AssignedAt,
		})
	}
	writeJSON(w, http.StatusOK, model.VerificationAssignmentsResponse{
		SchemaVersion: model.SchemaVersion, Assignments: items,
	})
}
