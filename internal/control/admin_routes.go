package control

import "net/http"

// adminRoutes registers every /admin endpoint; access control is applied by AdminHandler.
func (s *Service) adminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/overview", s.overview)
	mux.HandleFunc("POST /admin/enroll", s.enroll)
	mux.HandleFunc("POST /admin/nodes/{id}/test", s.testNode)
	mux.HandleFunc("POST /admin/nodes/{id}/action", s.action)
	mux.HandleFunc("POST /admin/nodes/{id}/revoke", s.revoke)
	mux.HandleFunc("POST /admin/nodes/{id}/capacity", s.setCapacity)
	mux.HandleFunc("POST /admin/hub/resolve", s.hubResolve)
	mux.HandleFunc("POST /admin/hub/approve", s.hubApprove)
	mux.HandleFunc("DELETE /admin/hub/{alias}", s.hubRemove)
	mux.HandleFunc("POST /admin/models/{alias}/deploy", s.deployModel)
	mux.HandleFunc("GET /admin/models/{alias}/status", s.modelStatus)
	mux.HandleFunc("POST /admin/devices/{id}/models", s.addSlotModel)
	mux.HandleFunc("POST /admin/slot-grants/{id}/retry", s.retrySlotGrant)
	mux.HandleFunc("POST /admin/slot-grants/{id}/discard", s.discardSlotGrant)
	mux.HandleFunc("GET /admin/import-leases", s.listImportLeases)
	mux.HandleFunc("DELETE /admin/import-leases/{id}", s.clearImportLease)
	mux.HandleFunc("GET /admin/audit", s.recentAudit)
	mux.HandleFunc("GET /admin/backup", s.backup)
	mux.HandleFunc("GET /admin/keys", s.listKeys)
	mux.HandleFunc("POST /admin/keys", s.createKey)
	mux.HandleFunc("POST /admin/keys/{id}/revoke", s.revokeKey)
}
