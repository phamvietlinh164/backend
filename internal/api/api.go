// Package api exposes the HTTP JSON API. It is a thin layer over the store and
// importer: it decodes requests, enforces input limits, maps domain errors to
// status codes and serialises responses. Routing uses the Gin framework; the
// public surface (NewServer / Handler) is unchanged, so Handler() still returns
// a standard http.Handler that the server and tests wire up as before.
package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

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

// Handler builds the fully-wired HTTP handler (routes + middleware). The
// returned *gin.Engine satisfies http.Handler.
func (s *Server) Handler() http.Handler {
	gin.SetMode(gin.ReleaseMode)

	// gin.New() (not Default) so we attach our own slog-based middleware
	// instead of Gin's default stdout logger/recovery.
	r := gin.New()
	r.Use(s.cors(), s.logging(), s.recoverer())

	api := r.Group("/api")
	{
		api.GET("/health", s.handleHealth)
		api.POST("/imports", s.handleImport)
		api.GET("/assets/roots", s.handleRoots)
		api.GET("/assets/search", s.handleSearch)
		api.GET("/assets/:id", s.handleGetAsset)
		api.GET("/assets/:id/children", s.handleChildren)
		api.GET("/assets/:id/ancestors", s.handleAncestors)
	}
	return r
}

// --- handlers ---

func (s *Server) handleHealth(c *gin.Context) {
	if err := s.store.Ping(c.Request.Context()); err != nil {
		writeError(c, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	count, _ := s.store.CountAssets(c.Request.Context())
	c.JSON(http.StatusOK, gin.H{"status": "ok", "asset_count": count})
}

type importResponse struct {
	TotalRows  int                  `json:"total_rows"`
	Imported   int                  `json:"imported"`
	Rejected   int                  `json:"rejected"`
	Committed  bool                 `json:"committed"`
	Rejections []importer.Rejection `json:"rejections"`
}

func (s *Server) handleImport(c *gin.Context) {
	// Preserve the exact upload-size guard and error messages from the stdlib
	// implementation by operating on the raw request.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadBytes)
	if err := c.Request.ParseMultipartForm(maxUploadBytes); err != nil {
		writeError(c, http.StatusBadRequest, "could not read upload (is it multipart form-data under field 'file'?)")
		return
	}
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		writeError(c, http.StatusBadRequest, "missing file: send the CSV as multipart field 'file'")
		return
	}
	defer file.Close()

	existing, err := s.store.ExistingTypes(c.Request.Context())
	if err != nil {
		s.logger.Error("loading existing assets", "err", err)
		writeError(c, http.StatusInternalServerError, "could not load existing assets")
		return
	}

	result, err := importer.Validate(file, existing)
	if err != nil {
		// The file itself could not be parsed (bad header, malformed CSV).
		writeError(c, http.StatusBadRequest, err.Error())
		return
	}

	committed := false
	if len(result.Accepted) > 0 {
		if err := s.store.ImportAssets(c.Request.Context(), result.Accepted); err != nil {
			// Persistence failed: nothing was committed for this upload.
			s.logger.Error("persisting import", "file", header.Filename, "err", err)
			writeError(c, http.StatusInternalServerError, "validation passed but persistence failed; no data was committed")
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

	c.JSON(http.StatusOK, importResponse{
		TotalRows:  result.TotalRows,
		Imported:   result.Imported,
		Rejected:   result.Rejected,
		Committed:  committed,
		Rejections: result.Rejections,
	})
}

func (s *Server) handleRoots(c *gin.Context) {
	roots, err := s.store.Roots(c.Request.Context())
	if err != nil {
		s.serverError(c, "loading roots", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"assets": roots})
}

// assetDetail is a single asset plus aggregate counts of its descendants by type.
type assetDetail struct {
	domain.Asset
	DescendantCounts map[string]int `json:"descendant_counts"`
	TotalDescendants int            `json:"total_descendants"`
}

func (s *Server) handleGetAsset(c *gin.Context) {
	id := c.Param("id")
	asset, err := s.store.GetAsset(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "asset not found")
		return
	}
	if err != nil {
		s.serverError(c, "loading asset", err)
		return
	}
	counts, err := s.store.SubtreeCounts(c.Request.Context(), id)
	if err != nil {
		s.serverError(c, "loading subtree counts", err)
		return
	}
	byType := map[string]int{}
	total := 0
	for t, n := range counts {
		byType[string(t)] = n
		total += n
	}
	c.JSON(http.StatusOK, assetDetail{Asset: *asset, DescendantCounts: byType, TotalDescendants: total})
}

func (s *Server) handleChildren(c *gin.Context) {
	id := c.Param("id")
	children, err := s.store.Children(c.Request.Context(), id)
	if err != nil {
		s.serverError(c, "loading children", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"assets": children})
}

func (s *Server) handleAncestors(c *gin.Context) {
	id := c.Param("id")
	ancestors, err := s.store.Ancestors(c.Request.Context(), id)
	if err != nil {
		s.serverError(c, "loading ancestors", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"assets": ancestors})
}

func (s *Server) handleSearch(c *gin.Context) {
	q := c.Query("q")
	typ := c.Query("type")
	if typ != "" && !domain.IsValidAssetType(domain.AssetType(typ)) {
		writeError(c, http.StatusBadRequest, "unsupported asset type filter")
		return
	}
	results, err := s.store.Search(c.Request.Context(), q, typ, 50)
	if err != nil {
		s.serverError(c, "searching", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"assets": results})
}

// --- helpers ---

func (s *Server) serverError(c *gin.Context, msg string, err error) {
	s.logger.Error(msg, "err", err)
	writeError(c, http.StatusInternalServerError, "internal server error")
}

// writeError emits the same {"error": "..."} body as the previous stdlib layer.
func writeError(c *gin.Context, status int, msg string) {
	c.JSON(status, gin.H{"error": msg})
}

// --- middleware ---

// cors mirrors the previous permissive CORS behaviour and short-circuits
// preflight OPTIONS requests (including those to otherwise-unmatched routes).
func (s *Server) cors() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// logging records one structured line per request via slog. The health
// endpoint is skipped: container healthchecks poll it every few seconds and
// would otherwise flood the logs with no operational value.
func (s *Server) logging() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.URL.Path == "/api/health" {
			c.Next()
			return
		}
		start := time.Now()
		c.Next()
		s.logger.Info("request",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
		)
	}
}

// recoverer turns a panic into a 500 JSON response, logged via slog.
func (s *Server) recoverer() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic recovered", "err", rec, "path", c.Request.URL.Path)
				if !c.Writer.Written() {
					writeError(c, http.StatusInternalServerError, "internal server error")
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}
