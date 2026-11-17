// Package api exposes the HTTP JSON API. It is a thin layer over the store and
// importer: it decodes requests, enforces input limits, maps domain errors to
// status codes and serialises responses. Routing uses the standard library
// method+pattern mux (Go 1.22+), so there is no third-party router dependency.
package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"gridassets/internal/domain"
	"gridassets/internal/importer"
	"gridassets/internal/store"
)

// maxUploadBytes caps the size of an uploaded CSV (32 MiB).
const maxUploadBytes = 32 << 20

// Server bundles the dependencies the handlers need.
type Server struct {
	store  *store.Store
	logger *slog.Logger
}

// NewServer constructs a Server.
func NewServer(st *store.Store, logger *slog.Logger) *Server {
	return &Server{store: st, logger: logger}
}

// Handler builds the fully-wired HTTP handler (routes + middleware).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("POST /api/imports", s.handleImport)
	mux.HandleFunc("GET /api/assets/roots", s.handleRoots)
	mux.HandleFunc("GET /api/assets/search", s.handleSearch)
	mux.HandleFunc("GET /api/assets/{id}", s.handleGetAsset)
	mux.HandleFunc("GET /api/assets/{id}/children", s.handleChildren)
	mux.HandleFunc("GET /api/assets/{id}/ancestors", s.handleAncestors)
	return s.recoverer(s.cors(s.logging(mux)))
}

// --- handlers ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Pool().Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	count, _ := s.store.CountAssets(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "asset_count": count})
}

type importResponse struct {
	TotalRows  int                  `json:"total_rows"`
	Imported   int                  `json:"imported"`
	Rejected   int                  `json:"rejected"`
	Committed  bool                 `json:"committed"`
	Rejections []importer.Rejection `json:"rejections"`
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
		writeError(w, http.StatusBadRequest, "could not read upload (is it multipart form-data under field 'file'?)")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing file: send the CSV as multipart field 'file'")
		return
	}
	defer file.Close()

	existing, err := s.store.ExistingTypes(r.Context())
	if err != nil {
		s.logger.Error("loading existing assets", "err", err)
		writeError(w, http.StatusInternalServerError, "could not load existing assets")
		return
	}

	result, err := importer.Validate(file, existing)
	if err != nil {
		// The file itself could not be parsed (bad header, malformed CSV).
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	committed := false
	if len(result.Accepted) > 0 {
		if err := s.store.ImportAssets(r.Context(), result.Accepted); err != nil {
			// Persistence failed: nothing was committed for this upload.
			s.logger.Error("persisting import", "file", header.Filename, "err", err)
			writeError(w, http.StatusInternalServerError, "validation passed but persistence failed; no data was committed")
			return
		}
		committed = true
	}

	s.logger.Info("import processed",
		"file", header.Filename,
		"total", result.TotalRows,
		"imported", result.Imported,
		"rejected", result.Rejected,
		"committed", committed,
	)

	writeJSON(w, http.StatusOK, importResponse{
		TotalRows:  result.TotalRows,
		Imported:   result.Imported,
		Rejected:   result.Rejected,
		Committed:  committed,
		Rejections: result.Rejections,
	})
}

func (s *Server) handleRoots(w http.ResponseWriter, r *http.Request) {
	roots, err := s.store.Roots(r.Context())
	if err != nil {
		s.serverError(w, "loading roots", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assets": roots})
}

// assetDetail is a single asset plus aggregate counts of its descendants by type.
type assetDetail struct {
	domain.Asset
	DescendantCounts map[string]int `json:"descendant_counts"`
	TotalDescendants int            `json:"total_descendants"`
}

func (s *Server) handleGetAsset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	asset, err := s.store.GetAsset(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "asset not found")
		return
	}
	if err != nil {
		s.serverError(w, "loading asset", err)
		return
	}
	counts, err := s.store.SubtreeCounts(r.Context(), id)
	if err != nil {
		s.serverError(w, "loading subtree counts", err)
		return
	}
	byType := map[string]int{}
	total := 0
	for t, n := range counts {
		byType[string(t)] = n
		total += n
	}
	writeJSON(w, http.StatusOK, assetDetail{Asset: *asset, DescendantCounts: byType, TotalDescendants: total})
}

func (s *Server) handleChildren(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	children, err := s.store.Children(r.Context(), id)
	if err != nil {
		s.serverError(w, "loading children", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assets": children})
}

func (s *Server) handleAncestors(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ancestors, err := s.store.Ancestors(r.Context(), id)
	if err != nil {
		s.serverError(w, "loading ancestors", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assets": ancestors})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	typ := r.URL.Query().Get("type")
	if typ != "" && !domain.IsValidAssetType(domain.AssetType(typ)) {
		writeError(w, http.StatusBadRequest, "unsupported asset type filter")
		return
	}
	results, err := s.store.Search(r.Context(), q, typ, 50)
	if err != nil {
		s.serverError(w, "searching", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"assets": results})
}

// --- helpers ---

func (s *Server) serverError(w http.ResponseWriter, msg string, err error) {
	s.logger.Error(msg, "err", err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// --- middleware ---

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic recovered", "err", rec, "path", r.URL.Path)
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
