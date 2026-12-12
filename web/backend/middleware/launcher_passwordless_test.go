package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLauncherPasswordlessAccess(t *testing.T) {
	const authority = "192.168.31.1:18800"
	const localAddress = "192.168.31.247:12345"

	next, err := IPAllowlist(IPAllowlistConfig{AllowedCIDRs: []string{"192.168.31.0/24"}}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	if err != nil {
		t.Fatal(err)
	}
	handler := LauncherPasswordless([]string{"192.168.31.1"}, next)

	for _, tc := range []struct {
		name      string
		method    string
		host      string
		remote    string
		origin    string
		fetchSite string
		status    int
	}{
		{name: "local read without a cookie", method: http.MethodGet, host: authority, remote: localAddress, status: http.StatusNoContent},
		{name: "same-origin save", method: http.MethodPut, host: authority, remote: localAddress, origin: "http://" + authority, status: http.StatusNoContent},
		{name: "outside allowed network", method: http.MethodGet, host: authority, remote: "192.168.32.2:12345", status: http.StatusForbidden},
		{name: "tunnel host without a cookie", method: http.MethodGet, host: "localhost:18800", remote: localAddress, status: http.StatusNoContent},
		{name: "cross-origin browser write", method: http.MethodPut, host: authority, remote: localAddress, fetchSite: "cross-site", status: http.StatusForbidden},
		{name: "cross-origin websocket", method: http.MethodGet, host: authority, remote: localAddress, origin: "https://other.example", status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://"+tc.host+"/api/workspace/settings/soul", nil)
			req.RemoteAddr = tc.remote
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
		})
	}
}
