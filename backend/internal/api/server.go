// Package api wires the HTTP layer: routing, middleware, and handlers that
// delegate to the auth, store, provider, and pool packages.
package api

import (
	"net/http"
	"net/netip"
	"sync"

	"github.com/unidisk/unidisk/internal/auth"
	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/discovery"
	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// Server holds the dependencies shared by all handlers.
type Server struct {
	store     *store.Store
	auth      *auth.Service
	tokens    *auth.TokenManager
	registry  *provider.Registry
	pool      *pool.Service
	scanner   *discovery.Scanner
	crypto    *crypto.Box
	publicURL string
	// Version is the running release, for signed-in users.
	Version string

	// Brute-force protection for password checks (ratelimit.go).
	limiter            *failLimiter
	trustedProxies     []netip.Prefix
	warnUntrustedProxy sync.Once

	receiving receivers    // chunks of uploads (receive.go)
	transfers *transfers   // transfers.go
	content   contentCache // what the pool holds (dashboard_handlers.go)

	// routes lists the registered route patterns (set by Handler).
	routes []string
}

// NewServer builds the API server. publicURL is the externally reachable base
// URL, used to construct OAuth redirect URIs.
func NewServer(s *store.Store, a *auth.Service, tm *auth.TokenManager, reg *provider.Registry, p *pool.Service, sc *discovery.Scanner, box *crypto.Box, publicURL string) *Server {
	return &Server{store: s, auth: a, tokens: tm, registry: reg, pool: p, scanner: sc, crypto: box, publicURL: publicURL,
		limiter: newFailLimiter(), transfers: newTransfers()}
}

// Handler returns the fully-routed HTTP handler, wrapped in CORS. The optional
// spa handler serves the built frontend for any non-/api path; pass nil in
// dev (Vite serves the SPA on its own port).
func (s *Server) Handler(spa http.Handler) http.Handler {
	mux := http.NewServeMux()
	// handle registers a route and records its pattern, so tests can check
	// that every route declares its access rule (authz_test.go).
	s.routes = s.routes[:0]
	handle := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, h)
		s.routes = append(s.routes, pattern)
	}

	// Health check (unauthenticated).
	handle("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Not part of the health check: outsiders needn't know what's running.
	handle("GET /api/version", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"version": s.Version})
	}))

	// Auth. The first admin is seeded from env on boot; there is no
	// self-registration endpoint.
	handle("POST /api/auth/login", s.handleLogin)
	handle("GET /api/auth/me", s.requireAuth(s.handleMe))
	// Changing your own password is allowed even with a pending forced change,
	// so it uses requireAuth (not requirePrivilege).
	handle("POST /api/auth/change-password", s.requireAuth(s.handleChangePassword))

	// Providers & accounts (providers.manage to mutate; others only learn
	// which providers are connected).
	handle("GET /api/providers", s.requirePrivilege(store.PrivProvidersManage, s.handleListProviders))
	handle("GET /api/accounts", s.requirePrivilege(store.PrivFilesView, s.handleListAccounts))
	handle("PUT /api/accounts/{id}", s.requirePrivilege(store.PrivProvidersManage, s.handleUpdateAccount))
	handle("POST /api/accounts", s.requirePrivilege(store.PrivProvidersManage, s.handleAddAccount))
	handle("DELETE /api/accounts/{id}", s.requirePrivilege(store.PrivProvidersManage, s.handleDeleteAccount))

	// Discovery: index content that already exists in an account. Scans are
	// managed with providers.manage; the indexed files are then visible
	// through the normal file endpoints (files.view).
	handle("POST /api/accounts/{id}/scan", s.requirePrivilege(store.PrivProvidersManage, s.handleStartScan))
	handle("DELETE /api/accounts/{id}/scan", s.requirePrivilege(store.PrivProvidersManage, s.handleStopScan))
	handle("GET /api/scans", s.requirePrivilege(store.PrivProvidersManage, s.handleListScans))

	// Files whose content is missing or changed at their provider (v1.9.0).
	handle("GET /api/integrity", s.requirePrivilege(store.PrivProvidersManage, s.handleIntegrity))
	handle("POST /api/integrity/check", s.requirePrivilege(store.PrivProvidersManage, s.handleCheckAgain))

	// Compressing what's stored (v1.10.0). It's about storage, not about files:
	// their content stays the same.
	handle("GET /api/compression", s.requirePrivilege(store.PrivProvidersManage, s.handleCompression))
	handle("GET /api/files/{id}/compression", s.requirePrivilege(store.PrivProvidersManage, s.handleFileCompression))
	handle("POST /api/files/{id}/compression", s.requirePrivilege(store.PrivProvidersManage, s.handleCompress))
	handle("DELETE /api/files/{id}/compression", s.requirePrivilege(store.PrivProvidersManage, s.handleStopCompressing))

	// OAuth "Connect" flow. /start needs providers.manage; /callback is the
	// provider redirect target and authenticates via the signed state param.
	handle("GET /api/oauth/{provider}/start", s.requirePrivilege(store.PrivProvidersManage, s.handleOAuthStart))
	handle("GET /api/oauth/{provider}/callback", s.handleOAuthCallback)

	// Files.
	handle("GET /api/files", s.requirePrivilege(store.PrivFilesView, s.handleListFiles))
	handle("GET /api/files/search", s.requirePrivilege(store.PrivFilesView, s.handleSearchFiles))
	// Sharing (v1.3.0): only an item's owner or files.all manages its shares.
	handle("GET /api/files/shared-with-me", s.requirePrivilege(store.PrivFilesView, s.handleSharedWithMe))
	handle("GET /api/files/shared-by-me", s.requirePrivilege(store.PrivFilesView, s.handleSharedByMe))
	// Personal lists: of whoever is signed in, so not with an API key.
	handle("GET /api/files/recent", s.requireSessionPrivilege(store.PrivFilesView, s.handleRecent))
	handle("GET /api/files/favorites", s.requireSessionPrivilege(store.PrivFilesView, s.handleFavorites))
	handle("PUT /api/files/{id}/favorite", s.requireSessionPrivilege(store.PrivFilesView, s.handleAddFavorite))
	handle("DELETE /api/files/{id}/favorite", s.requireSessionPrivilege(store.PrivFilesView, s.handleRemoveFavorite))
	handle("GET /api/files/{id}/access", s.requirePrivilege(store.PrivFilesView, s.handleGetAccess))
	// Changing who sees something is a change: it needs files.upload, so a
	// read-only API key (or a Viewer) can't do it.
	handle("PUT /api/files/{id}/access", s.requirePrivilege(store.PrivFilesUpload, s.handlePutAccess))
	handle("PUT /api/files/access", s.requirePrivilege(store.PrivFilesUpload, s.handleBulkAccess))
	// The share picker: signed-in people only (no API keys), and only
	// searches of at least 2 characters return users (at most 10).
	handle("GET /api/directory", s.requireSessionPrivilege(store.PrivFilesView, s.handleDirectory))
	handle("POST /api/files/folder", s.requirePrivilege(store.PrivFilesUpload, s.handleCreateFolder))
	handle("POST /api/files/upload", s.requirePrivilege(store.PrivFilesUpload, s.handleUpload))
	// Large files in chunks, which can go on after a dropped connection.
	handle("POST /api/uploads", s.requirePrivilege(store.PrivFilesUpload, s.handleStartUpload))
	handle("GET /api/uploads/{id}", s.requirePrivilege(store.PrivFilesUpload, s.handleGetUpload))
	handle("PUT /api/uploads/{id}", s.requirePrivilege(store.PrivFilesUpload, s.handleSendChunk))
	handle("DELETE /api/uploads/{id}", s.requirePrivilege(store.PrivFilesUpload, s.handleCancelUpload))
	handle("GET /api/transfers", s.requirePrivilege(store.PrivFilesView, s.handleTransfers))
	handle("POST /api/files/move", s.requirePrivilege(store.PrivFilesUpload, s.handleMoveFiles))
	handle("GET /api/files/{id}/download", s.requirePrivilege(store.PrivFilesDownload, s.handleDownload))
	// Playing video and audio: a session makes an address that holds its own
	// token, because a player can't send the session's.
	handle("POST /api/files/{id}/stream", s.requireSessionPrivilege(store.PrivFilesDownload, s.handleCreateStream))
	handle("GET /api/stream/{token}", s.handleStream)
	// Folders as ZIP archives, in the same way (zip_handlers.go).
	handle("GET /api/files/{id}/zip", s.requirePrivilege(store.PrivFilesDownload, s.handleZip))
	handle("POST /api/files/{id}/zip", s.requireSessionPrivilege(store.PrivFilesDownload, s.handleCreateZip))
	handle("GET /api/zip/{token}", s.handleZipByToken)
	handle("PUT /api/files/{id}", s.requirePrivilege(store.PrivFilesUpload, s.handleRenameFile))
	handle("DELETE /api/files/{id}", s.requirePrivilege(store.PrivFilesDelete, s.handleDeleteFile))

	// Older versions.
	handle("POST /api/files/conflicts", s.requirePrivilege(store.PrivFilesUpload, s.handleConflicts))
	handle("PUT /api/files/{id}/content", s.requirePrivilege(store.PrivFilesUpload, s.handleReplaceContent))
	handle("GET /api/files/{id}/versions", s.requirePrivilege(store.PrivFilesView, s.handleListVersions))
	handle("GET /api/files/{id}/versions/{version}/download", s.requirePrivilege(store.PrivFilesDownload, s.handleDownloadVersion))
	handle("POST /api/files/{id}/versions/{version}/restore", s.requirePrivilege(store.PrivFilesUpload, s.handleRestoreVersion))
	handle("DELETE /api/files/{id}/versions/{version}", s.requirePrivilege(store.PrivFilesDelete, s.handleDeleteVersion))

	// The recycle bin.
	handle("GET /api/trash", s.requirePrivilege(store.PrivFilesDelete, s.handleListTrash))
	handle("POST /api/trash/{id}/restore", s.requirePrivilege(store.PrivFilesDelete, s.handleRestore))
	handle("DELETE /api/trash/{id}", s.requirePrivilege(store.PrivFilesDelete, s.handlePurge))
	handle("DELETE /api/trash", s.requirePrivilege(store.PrivFilesDelete, s.handleEmptyTrash))

	// Dashboard.
	handle("GET /api/me/usage", s.requirePrivilege(store.PrivFilesView, s.handleMyUsage))
	handle("GET /api/stats", s.requirePool(s.handleStats))
	handle("GET /api/stats/users", s.requirePool(s.handleUserStats))

	// Settings (routing threshold).
	handle("GET /api/settings", s.requirePrivilege(store.PrivFilesView, s.handleGetSettings))
	handle("PUT /api/settings", s.requirePrivilege(store.PrivSettingsManage, s.handleUpdateSettings))

	// User management (users.manage).
	handle("GET /api/users", s.requirePrivilege(store.PrivUsersManage, s.handleListUsers))
	handle("POST /api/users", s.requirePrivilege(store.PrivUsersManage, s.handleCreateUser))
	handle("PUT /api/users/{id}/role", s.requirePrivilege(store.PrivUsersManage, s.handleSetUserRole))
	handle("PUT /api/users/{id}/password", s.requirePrivilege(store.PrivUsersManage, s.handleResetUserPassword))
	handle("DELETE /api/users/{id}", s.requirePrivilege(store.PrivUsersManage, s.handleDeleteUser))

	// Roles. Listing is needed both by user managers (to assign) and role
	// managers (to edit), so it's gated by either; the rest need roles.manage.
	handle("GET /api/roles", s.requireAuth(s.handleListRolesGated))
	handle("GET /api/privileges", s.requirePrivilege(store.PrivRolesManage, s.handleListPrivileges))
	handle("POST /api/roles", s.requirePrivilege(store.PrivRolesManage, s.handleCreateRole))
	handle("PUT /api/roles/{id}", s.requirePrivilege(store.PrivRolesManage, s.handleUpdateRole))
	handle("DELETE /api/roles/{id}", s.requirePrivilege(store.PrivRolesManage, s.handleDeleteRole))

	// API keys — session-only (a key can never mint or revoke keys). The
	// create handler caps requested privileges to what the user holds.
	handle("GET /api/keys", s.requireSession(s.handleListAPIKeys))
	handle("GET /api/keys/grantable", s.requireSession(s.handleListGrantablePrivileges))
	handle("POST /api/keys", s.requireSession(s.handleCreateAPIKey))
	handle("DELETE /api/keys/{id}", s.requireSession(s.handleDeleteAPIKey))

	// Presigned public download links — session-only management; creating one
	// needs files.download, and everyone's are seen and revoked with
	// shares.manage.
	handle("GET /api/presigned", s.requireLinks(s.handleListPresigned))
	handle("POST /api/presigned", s.requireSessionPrivilege(store.PrivFilesDownload, s.handleCreatePresigned))
	handle("PUT /api/presigned/{id}", s.requireSessionPrivilege(store.PrivFilesDownload, s.handleChangePresigned))
	handle("GET /api/presigned/{id}/activity", s.requireSessionPrivilege(store.PrivFilesDownload, s.handleLinkActivity))
	handle("DELETE /api/presigned/{id}", s.requireLinks(s.handleDeletePresigned))

	// Public links (public_links.go): unauthenticated. The token is the
	// credential, with the link's password if it has one; these must NOT be
	// behind auth middleware.
	handle("GET /s/{token}", s.handlePublicLink)
	handle("POST /s/{token}", s.handleLinkPassword)
	handle("GET /s/{token}/f/{id}", s.handlePublicItem)
	handle("GET /s/{token}/zip", s.handlePublicZip)

	// Upload requests: outsiders send files into a folder. Managing them is for
	// sessions only (request_handlers.go).
	handle("GET /api/upload-requests", s.requireSessionPrivilege(store.PrivFilesUpload, s.handleListRequests))
	handle("POST /api/upload-requests", s.requireSessionPrivilege(store.PrivFilesUpload, s.handleCreateRequest))
	handle("GET /api/upload-requests/waiting", s.requireSessionPrivilege(store.PrivFilesUpload, s.handleRequestsWaiting))
	handle("PUT /api/upload-requests/{id}", s.requireSessionPrivilege(store.PrivFilesUpload, s.handleChangeRequest))
	handle("DELETE /api/upload-requests/{id}", s.requireSessionPrivilege(store.PrivFilesUpload, s.handleCloseRequest))
	handle("GET /api/upload-requests/{id}/files", s.requireSessionPrivilege(store.PrivFilesUpload, s.handleReceivedFiles))
	handle("GET /api/upload-requests/{id}/files/{file}/download", s.requireSessionPrivilege(store.PrivFilesDownload, s.handleDownloadReceived))
	handle("POST /api/upload-requests/{id}/review", s.requireSessionPrivilege(store.PrivFilesUpload, s.handleReview))
	// Their public side (public_uploads.go): unauthenticated, like /s/.
	handle("GET /u/{token}", s.handleUploadPage)
	handle("POST /u/{token}", s.handleRequestPassword)
	handle("POST /u/{token}/uploads", s.handleStartSending)
	handle("GET /u/{token}/uploads/{id}", s.handleGetSending)
	handle("PUT /u/{token}/uploads/{id}", s.handleSendPart)
	handle("DELETE /u/{token}/uploads/{id}", s.handleCancelSending)

	// SPA fallback for the built frontend (production single-container mode).
	if spa != nil {
		mux.Handle("/", spa)
	}

	return withCORS(mux)
}
