package server

import "net/http"

func (s *Server) handleAdminContactSyncNotImplemented(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "identity", r.Method); !ok {
		return
	}
	writeError(w, r, NewHTTPError(http.StatusNotImplemented, "contact_sync_operation_pending", "Contact sync operation is not implemented yet"))
}
