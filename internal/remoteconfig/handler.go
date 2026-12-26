package remoteconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"soapbox-server/internal/httpx"
)

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Options configures optional remoteconfig asset and URL behavior.
type Options struct {
	AssetsDir     string
	PublicBaseURL string
}

// Handler serves external JSON remote configuration, catalog, and asset files safely.
type Handler struct {
	baseDir       string
	assetsDir     string
	publicBaseURL string
}

// NewHandler creates a remoteconfig Handler rooted at baseDir.
func NewHandler(baseDir string) *Handler {
	return NewHandlerWithOptions(baseDir, Options{})
}

// NewHandlerWithOptions creates a remoteconfig Handler with explicit asset directory and base URL options.
func NewHandlerWithOptions(baseDir string, opts Options) *Handler {
	return &Handler{
		baseDir:       baseDir,
		assetsDir:     opts.AssetsDir,
		publicBaseURL: strings.TrimRight(strings.TrimSpace(opts.PublicBaseURL), "/"),
	}
}

// Get returns a validated JSON config file from baseDir with a SHA-256 ETag.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !namePattern.MatchString(name) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_config_name", "config name must match [a-zA-Z0-9_-]{1,64}")
		return
	}

	targetAbs, ok := h.resolveSafePath(h.baseDir, name+".json")
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_config_name", "config path escapes base directory")
		return
	}

	data, err := os.ReadFile(targetAbs)
	if errors.Is(err, os.ErrNotExist) {
		httpx.WriteError(w, http.StatusNotFound, "config_not_found", "requested configuration not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "config_error", "failed to read configuration")
		return
	}

	if !json.Valid(data) {
		httpx.WriteError(w, http.StatusInternalServerError, "invalid_config_file", "configuration file contains invalid JSON")
		return
	}

	writeJSONWithETag(w, data)
}

// SessionConfig serves a flat JSON object for Rovio session configuration (GET /configuration/1.0/sessions/my).
func (h *Handler) SessionConfig(w http.ResponseWriter, r *http.Request) {
	targetAbs, ok := h.resolveSafePath(h.baseDir, "session.json")
	if !ok {
		httpx.WriteError(w, http.StatusInternalServerError, "config_error", "invalid config directory")
		return
	}

	data, err := os.ReadFile(targetAbs)
	if errors.Is(err, os.ErrNotExist) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "config_error", "failed to read session configuration")
		return
	}

	if !isFlatPrimitiveJSONObject(data) {
		slog.Warn("invalid_session_config_json", "path", targetAbs)
		httpx.WriteError(w, http.StatusInternalServerError, "invalid_config_file", "session.json must be a flat JSON object with primitive values")
		return
	}

	writeJSONWithETag(w, bytes.TrimSpace(data))
}

// CatalogProducts serves configurable catalog products (GET /catalog/3.0/products).
func (h *Handler) CatalogProducts(w http.ResponseWriter, r *http.Request) {
	targetAbs, ok := h.resolveSafePath(h.baseDir, "catalog.json")
	if !ok {
		httpx.WriteError(w, http.StatusInternalServerError, "config_error", "invalid config directory")
		return
	}

	data, err := os.ReadFile(targetAbs)
	if errors.Is(err, os.ErrNotExist) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"products": []any{}})
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "config_error", "failed to read catalog configuration")
		return
	}
	if !json.Valid(data) {
		httpx.WriteError(w, http.StatusInternalServerError, "invalid_config_file", "catalog.json contains invalid JSON")
		return
	}

	writeJSONWithETag(w, bytes.TrimSpace(data))
}

type assetManifest struct {
	Assets []assetManifestEntry `json:"assets"`
}

type assetManifestEntry struct {
	Name                string `json:"name"`
	File                string `json:"file"`
	OS                  string `json:"os,omitempty"`
	DistributionChannel string `json:"distributionChannel,omitempty"`
	ClientVersion       string `json:"clientVersion,omitempty"`
}

type assetResponseEntry struct {
	Name                string `json:"name"`
	CDNURL              string `json:"cdnURL"`
	Hash                string `json:"hash"`
	Size                int64  `json:"size"`
	OS                  string `json:"os,omitempty"`
	DistributionChannel string `json:"distributionChannel,omitempty"`
	ClientVersion       string `json:"clientVersion,omitempty"`
}

// AssetsLookup resolves requested asset metadata and CDN URLs from assets.json (GET /assets/2.0/asset).
func (h *Handler) AssetsLookup(w http.ResponseWriter, r *http.Request) {
	rawNames := strings.TrimSpace(r.URL.Query().Get("assetNames"))
	slog.Info("rcs_asset_lookup", "assetNames", rawNames, "query", r.URL.RawQuery)

	manifest, err := h.loadAssetManifest()
	if err != nil || len(manifest.Assets) == 0 || strings.TrimSpace(h.assetsDir) == "" {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "asset not available")
		return
	}

	requested := make(map[string]struct{})
	if rawNames != "" {
		for _, part := range strings.Split(rawNames, ",") {
			if name := strings.TrimSpace(part); name != "" {
				requested[name] = struct{}{}
			}
		}
	}

	baseURL := h.requestBaseURL(r)
	out := make([]assetResponseEntry, 0)
	for _, entry := range manifest.Assets {
		if entry.Name == "" || entry.File == "" {
			continue
		}
		if len(requested) > 0 {
			if _, ok := requested[entry.Name]; !ok {
				continue
			}
		}
		fileAbs, ok := h.resolveSafePath(h.assetsDir, entry.File)
		if !ok {
			continue
		}
		raw, err := os.ReadFile(fileAbs)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(raw)
		out = append(out, assetResponseEntry{
			Name:                entry.Name,
			CDNURL:              baseURL + "/assets/2.0/files/" + url.PathEscape(entry.Name),
			Hash:                hex.EncodeToString(sum[:]),
			Size:                int64(len(raw)),
			OS:                  entry.OS,
			DistributionChannel: entry.DistributionChannel,
			ClientVersion:       entry.ClientVersion,
		})
	}

	if len(out) == 0 {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "asset not available")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"assets": out})
}

// ServeAssetFile serves a static asset file from AssetsDir (GET /assets/2.0/files/{name}).
func (h *Handler) ServeAssetFile(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	if name == "" || strings.TrimSpace(h.assetsDir) == "" {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}

	relFile := name
	if manifest, err := h.loadAssetManifest(); err == nil {
		for _, entry := range manifest.Assets {
			if entry.Name == name && entry.File != "" {
				relFile = entry.File
				break
			}
		}
	}

	fileAbs, ok := h.resolveSafePath(h.assetsDir, relFile)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_asset_name", "asset path escapes base directory")
		return
	}

	raw, err := os.ReadFile(fileAbs)
	if errors.Is(err, os.ErrNotExist) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "asset_error", "failed to read asset")
		return
	}

	sum := sha256.Sum256(raw)
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (h *Handler) loadAssetManifest() (assetManifest, error) {
	targetAbs, ok := h.resolveSafePath(h.baseDir, "assets.json")
	if !ok {
		return assetManifest{}, errors.New("invalid config directory")
	}
	data, err := os.ReadFile(targetAbs)
	if err != nil {
		return assetManifest{}, err
	}
	var m assetManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return assetManifest{}, err
	}
	return m, nil
}

func (h *Handler) resolveSafePath(dir, relFile string) (string, bool) {
	baseAbs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	targetAbs, err := filepath.Abs(filepath.Join(baseAbs, relFile))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", false
	}
	return targetAbs, true
}

func (h *Handler) requestBaseURL(r *http.Request) string {
	if h.publicBaseURL != "" {
		return h.publicBaseURL
	}
	scheme := "http"
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		if first, _, ok := strings.Cut(proto, ","); ok {
			proto = first
		}
		scheme = strings.TrimSpace(proto)
	} else if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost:8080"
	}
	return scheme + "://" + host
}

func writeJSONWithETag(w http.ResponseWriter, data []byte) {
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func isFlatPrimitiveJSONObject(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return false
	}
	for _, v := range obj {
		switch v.(type) {
		case string, bool, json.Number:
		default:
			return false
		}
	}
	return true
}
