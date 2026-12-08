package server

import "net/http"

// Contact sync manages organization-wide identities and credentials. Reuse the
// existing platform-admin permission boundary, not team-level identity access.
func (s *Server) requireContactSyncAdmin(w http.ResponseWriter, r *http.Request) (AdminUser, bool) {
	return s.requireAdmin(w, r, "contact_sync", r.Method)
}
