package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"time"
)

func buildMux(evolver *Evolver) *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})

	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, evolver.Status(r.Context()))
	})

	mux.HandleFunc("POST /deploy", func(w http.ResponseWriter, r *http.Request) {
		var req DeployRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"status": "failed", "detail": "invalid JSON body: " + err.Error()})
			return
		}
		rec, code := evolver.Deploy(r.Context(), req)
		writeJSON(w, code, rec)
	})

	mux.HandleFunc("POST /rollback", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Target string `json:"target"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"status": "failed", "detail": "invalid JSON body: " + err.Error()})
			return
		}
		rec, code := evolver.Rollback(r.Context(), req.Target)
		writeJSON(w, code, rec)
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9099", "loopback listen address")
	flag.Parse()

	evolver := NewDefaultEvolver()
	srv := &http.Server{
		Addr:              *addr,
		Handler:           buildMux(evolver),
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("[alice-evolve] listening on http://%s", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("[alice-evolve] server failed: %v", err)
	}
}
