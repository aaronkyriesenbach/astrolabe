package kinds

import "strings"

type Operation struct {
	Method string
	Path   string
}

var operationList = []string{
	"GET /health",
	"GET /app-info",
	"GET /auth/login-options",
	"GET /auth/setup-status",
	"POST /auth/setup",
	"POST /auth/login",
	"POST /auth/refresh",
	"GET /auth/me",

	"GET /app-settings",
	"PATCH /app-settings/{key}",
	"GET /app-settings/upload-pattern",
	"PUT /app-settings/upload-pattern",
	"GET /app-settings/upload-pattern-folder",
	"PUT /app-settings/upload-pattern-folder",
	"GET /app-settings/download-pattern",
	"PUT /app-settings/download-pattern",
	"GET /app-settings/cross-platform-path-sanitization",
	"PUT /app-settings/cross-platform-path-sanitization",
	"GET /app-settings/invitation-lifetime",
	"PUT /app-settings/invitation-lifetime",
	"GET /app-settings/starting-permissions",
	"PUT /app-settings/starting-permissions",
	"GET /app-settings/default-library-access",
	"PUT /app-settings/default-library-access",
	"GET /app-settings/api-keys",
	"PUT /app-settings/api-keys",

	"GET /app-settings/oidc/providers",
	"POST /app-settings/oidc/providers",
	"PUT /app-settings/oidc/providers/{slug}",
	"DELETE /app-settings/oidc/providers/{slug}",
	"PUT /app-settings/oidc/providers/reorder",
	"GET /app-settings/oidc/providers/{slug}/group-mappings",
	"POST /app-settings/oidc/providers/{slug}/group-mappings",
	"DELETE /app-settings/oidc/providers/{slug}/group-mappings/{id}",

	"GET /libraries",
	"POST /libraries",
	"PATCH /libraries/{id}",
	"DELETE /libraries/{id}",

	"GET /email/providers",
	"POST /email/providers",
	"PUT /email/providers/{id}",
	"DELETE /email/providers/{id}",
	"PATCH /email/providers/{id}/default",
	"PATCH /email/providers/{id}/system",
	"PATCH /email/providers/{id}/share",
	"DELETE /email/providers/system",

	"GET /metadata-preferences/providers",
	"PUT /metadata-preferences/providers",
	"GET /metadata-preferences/global",
	"PUT /metadata-preferences/global",
	"GET /metadata-preferences/libraries/{id}",
	"PUT /metadata-preferences/libraries/{id}",
	"DELETE /metadata-preferences/libraries/{id}",
	"GET /metadata-score/weights",
	"PATCH /metadata-score/weights",

	"GET /book-metadata-fetch/config",
	"PUT /book-metadata-fetch/config",
	"GET /book-metadata-fetch/config/libraries/{id}",
	"PUT /book-metadata-fetch/config/libraries/{id}",

	"GET /book-dock/settings",
	"PUT /book-dock/settings",
	"GET /book-dock/docks/admin",
	"PUT /book-dock/docks/{id}",

	"GET /admin/ai/settings",
	"GET /admin/ai/connections",
	"POST /admin/ai/connections",
	"PATCH /admin/ai/connections/{id}",
	"DELETE /admin/ai/connections/{id}",
	"PUT /admin/ai/settings/slots",
	"PUT /admin/ai/settings/budget",
	"PUT /admin/ai/settings/features/{id}",

	"GET /admin/book-request-automation",
	"PUT /admin/book-request-automation",
	"GET /admin/request-indexer-managers",
	"POST /admin/request-indexer-managers",
	"PUT /admin/request-indexer-managers/{id}",
	"DELETE /admin/request-indexer-managers/{id}",
	"GET /admin/request-indexers",
	"POST /admin/request-indexers",
	"PUT /admin/request-indexers/{id}",
	"DELETE /admin/request-indexers/{id}",
	"GET /admin/download-clients",
	"POST /admin/download-clients",
	"PUT /admin/download-clients/{id}",
	"DELETE /admin/download-clients/{id}",
}

func Operations() []Operation {
	out := make([]Operation, 0, len(operationList))
	for _, line := range operationList {
		method, path, _ := strings.Cut(line, " ")
		out = append(out, Operation{Method: method, Path: path})
	}
	return out
}

func NormalizePath(path string) string {
	segments := strings.Split(path, "/")
	for i, seg := range segments {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			segments[i] = "{}"
		}
	}
	return strings.Join(segments, "/")
}
