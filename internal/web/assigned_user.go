package web

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

// assignedUserPreview names the current and the new assigned user; "" means
// nobody.
type assignedUserPreview struct {
	MachineID, DisplayName, UserID, Current, Target, Key string
	Revision                                             int64
}

// assignedUserName is the assigned user's login, or id when the login is
// unknown; "" means nobody is assigned.
func assignedUserName(id, login string) string {
	if login != "" {
		return safeWebDerivedText(login, nil)
	}
	if id != "" {
		return safeWebDerivedText(id, nil)
	}
	return ""
}

func assignedUserDirectory(status tailnet.Status) tailnet.UserDirectory {
	directory := tailnet.Users(status)
	users := make([]tailnet.User, 0, len(directory.Users))
	for _, user := range directory.Users {
		if strings.TrimSpace(user.Login) == "" {
			continue
		}
		user.Login = safeWebDerivedText(user.Login, nil)
		users = append(users, user)
	}
	directory.Users = users
	return directory
}

func (s *Server) previewMachineAssignedUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	failed := localized("flows.assigned_user.preview_failed")
	m, err := s.store.GetMachine(id)
	if err != nil {
		s.renderRefusal(w, r, http.StatusNotFound, id, "/machines", failed, localized("action.refusal.machine_not_found"))
		return
	}
	back := "/machines/" + id
	revision, err := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	if err != nil || revision != m.AssignedUserRevision {
		s.renderRefusal(w, r, http.StatusPreconditionFailed, id, back, failed, localized("flows.refusal.revision_conflict"))
		return
	}
	if m.RetiredAt != nil {
		s.renderRefusal(w, r, http.StatusConflict, id, back, failed, localized("flows.refusal.machine_retired"))
		return
	}
	userID := r.FormValue("user_id")
	target := ""
	if userID != store.AssignedUserNone {
		directory := s.assignedUserDirectoryForRequest(r, s.tailnet.Get(r.Context()))
		if !directory.Available {
			s.renderRefusal(w, r, http.StatusServiceUnavailable, id, back, failed, localized("machine.assignee.directory_unavailable"))
			return
		}
		found := false
		for _, user := range directory.Users {
			if user.UserID == userID {
				target = user.Login
				found = true
				break
			}
		}
		if !found {
			s.renderRefusal(w, r, http.StatusBadRequest, id, back, failed, localized("flows.refusal.user_not_in_roster"))
			return
		}
	}
	key, err := operator.NewIdempotencyKey("web-machine-assigned-user")
	if err != nil {
		log.Printf("assigned user preview failed to generate idempotency key machine=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, back, failed, localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "machine_assigned_user_review.html", page{ReturnTo: machineActionsURL(id), Title: "確認指派使用者", TitleText: localized("flows.assigned_user.page"), Nav: "machines-detail", AssignedUserPreview: &assignedUserPreview{
		MachineID: id, DisplayName: m.DisplayName, UserID: userID, Revision: revision, Current: assignedUserName(m.AssignedUserID, m.AssignedUserLogin), Target: target, Key: key,
	}})
}

func (s *Server) doMachineAssignedUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	revision, err := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	var expected *int64
	if err == nil {
		expected = &revision
	}
	_, err = s.operator.ChangeMachineAssignedUser(r.Context(), operator.MachineAssignedUserRequest{
		MachineID: id, UserID: r.FormValue("user_id"), ExpectedRevision: expected,
		ConfirmDisplayName: r.FormValue("confirm_display_name"), IdempotencyKey: r.FormValue("idempotency_key"), Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "assigned user", id, "/machines/"+id, localized("flows.assigned_user.failed"))
		return
	}
	http.Redirect(w, r, "/machines/"+id, http.StatusSeeOther)
}

// The first local admin can own machines without a Tailscale directory.
func (s *Server) assignedUserDirectoryForRequest(r *http.Request, status tailnet.Status) tailnet.UserDirectory {
	directory := assignedUserDirectory(status)
	if p, ok := operatorauth.PrincipalFromContext(r.Context()); ok && p.AuthMethod == operatorauth.AuthMethodLocalAccountSession {
		directory.Available = true
		directory.Unavailable = ""
		directory.Users = append(directory.Users, tailnet.User{UserID: p.TailnetUserID, Login: p.TailnetUserLogin})
	}
	return directory
}
