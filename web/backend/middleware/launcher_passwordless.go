package middleware

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// LauncherPasswordless restricts requests to the configured listener hosts and
// rejects cross-origin browser requests. The caller still applies IPAllowlist.
func LauncherPasswordless(bindHosts []string, next http.Handler) http.Handler {
	hosts := make(map[string]bool, len(bindHosts))
	for _, host := range bindHosts {
		host = strings.ToLower(strings.Trim(host, "[]"))
		hosts[host] = true
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			hosts["localhost"] = true
		}
	}

	protected := http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if !hosts[strings.ToLower(strings.Trim(host, "[]"))] {
			rejectByPolicy(w, r)
			return
		}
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
