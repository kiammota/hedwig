package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
)

func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, prefix))
}

func secureEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func (s *server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Public health check, webhook endpoints, console static assets, and console login bypass bearer auth.
		if (r.Method == http.MethodGet && (r.URL.Path == "/hedwig" || r.URL.Path == "/hedwig/console" || r.URL.Path == "/hedwig/console/" || strings.HasPrefix(r.URL.Path, "/hedwig/console/assets/") ||
			(s.buildType == "dev" && (r.URL.Path == "/hedwig/swagger" || r.URL.Path == "/hedwig/swagger/" || r.URL.Path == "/hedwig/swagger/openapi.yaml")))) ||
			r.URL.Path == "/hedwig/webhooks/whatsapp" ||
			r.URL.Path == "/hedwig/webhooks/evolution" ||
			(r.Method == http.MethodPost && r.URL.Path == "/hedwig/console/api/login") {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/hedwig/console/api/logout" {
			if r.Header.Get("X-Requested-With") != "HedwigConsole" && bearerToken(r) == "" {
				writeError(w, http.StatusForbidden, "missing csrf header")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		token := bearerToken(r)
		if strings.HasPrefix(r.URL.Path, "/hedwig/admin/") || strings.HasPrefix(r.URL.Path, "/hedwig/console/api/") || r.URL.Path == "/hedwig/metrics" {
			hasAdminToken := false
			hasConsoleSession := false
			consoleUser := ""
			if token != "" {
				if !secureEqual(token, s.adminToken) {
					w.Header().Set("WWW-Authenticate", "Bearer")
					writeError(w, http.StatusUnauthorized, "unauthorized")
					return
				}
				hasAdminToken = true
				consoleUser = "admin-token"
			}
			if c, err := r.Cookie(consoleSessionCookieName); err == nil {
				if user, ok := s.consoleSessions.validate(c.Value); ok {
					if !hasAdminToken && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Requested-With") != "HedwigConsole" {
						writeError(w, http.StatusForbidden, "missing csrf header")
						return
					}
					hasConsoleSession = true
					if consoleUser == "" {
						consoleUser = user
					}
				}
			}
			if !hasAdminToken && !hasConsoleSession {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			isTemplateValidation := r.Method == http.MethodPost && r.URL.Path == "/hedwig/console/api/templates/validate"
			requiresTemplateAdmin := strings.HasPrefix(r.URL.Path, "/hedwig/console/api/templates/") && !isTemplateValidation
			requiresAdminToken := strings.HasPrefix(r.URL.Path, "/hedwig/admin/") || requiresTemplateAdmin || r.URL.Path == "/hedwig/console/api/settings" || r.URL.Path == "/hedwig/metrics"
			if requiresAdminToken && !hasAdminToken {
				writeError(w, http.StatusForbidden, "admin token required")
				return
			}
			r.Header.Set("X-Hedwig-Internal-Service", "admin")
			ctx := context.WithValue(r.Context(), serviceContextKey, "admin")
			ctx = context.WithValue(ctx, consoleUserContextKey, consoleUser)
			ctx = context.WithValue(ctx, adminAuthorizedContextKey, hasAdminToken)
			r = r.WithContext(ctx)
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/hedwig") || token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		service, ok, err := s.services.Authenticate(r.Context(), token)
		if err != nil {
			slog.Error("service authentication failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "authentication unavailable")
			return
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		r.Header.Set("X-Hedwig-Internal-Service", service)
		r = r.WithContext(context.WithValue(r.Context(), serviceContextKey, service))
		next.ServeHTTP(w, r)
	})
}

func serviceFromContext(ctx context.Context) string {
	service, _ := ctx.Value(serviceContextKey).(string)
	return service
}

func consoleUserFromContext(ctx context.Context) string {
	user, _ := ctx.Value(consoleUserContextKey).(string)
	return user
}

func adminAuthorizedFromContext(ctx context.Context) bool {
	ok, _ := ctx.Value(adminAuthorizedContextKey).(bool)
	return ok
}
