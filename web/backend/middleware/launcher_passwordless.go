package middleware

import (
	"net/http"
	"net/url"
	"strings"
)

// LauncherPasswordless rejects cross-origin browser requests while allowing
// requests from any Host permitted by IPAllowlist.
func LauncherPasswordless(_ []string, next http.Handler) http.Handler {
	protected := http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Check the Origin on WebSocket upgrades as well as ordinary requests.
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				rejectByPolicy(w, r)
				return
			}
		}
		protected.ServeHTTP(w, r)
	})
}
