package plugin

import (
	"net/http"
)

// cacheStatus lets a client key read its own session's prompt cache expiry, keepalive pings included.
func (a *App) cacheStatus(req ManagementRequest, access viewAccess) ManagementResponse {
	if !access.APIKey {
		return apiKeyUnauthorized()
	}
	view, found, err := a.store.CacheStatus(access.Scope, req.Query.Get("session_id"))
	if err != nil {
		return viewErrorResponse(access, err)
	}
	if !found {
		return apiKeyJSONError(http.StatusNotFound, "not_found", "Session not found")
	}
	return apiKeyJSON(http.StatusOK, visitorCacheStatus(view))
}
