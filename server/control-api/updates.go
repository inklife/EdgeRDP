package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	updatePlatform     = "windows-amd64"
	updateManifestName = "windows-amd64.json"
	updatePackageName  = "EdgeRDP-windows-amd64.exe"
	maxUpdateUpload    = 128 << 20
)

var validUpdateVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type UpdateManifest struct {
	Version       string `json:"version"`
	Channel       string `json:"channel"`
	Platform      string `json:"platform"`
	URL           string `json:"url"`
	SHA256        string `json:"sha256"`
	Size          int64  `json:"size"`
	Notes         string `json:"notes,omitempty"`
	Signature     string `json:"signature,omitempty"`
	PublishedAt   string `json:"published_at"`
	MinGUIVersion string `json:"min_gui_version,omitempty"`
}

type updateUploadResult struct {
	Manifest        UpdateManifest `json:"manifest"`
	Path            string         `json:"path"`
	VersionSource   string         `json:"version_source,omitempty"`
	SignatureSource string         `json:"signature_source,omitempty"`
}

type updateVersionSuggestion struct {
	Version string
	Source  string
}

func (a *API) handlePublicUpdateManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	channel, platform, ok := parseUpdatePath(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "update manifest not found")
		return
	}
	channel = sanitizeUpdateChannel(channel)
	if platform != updatePlatform || channel == "" {
		writeError(w, http.StatusNotFound, "update manifest not found")
		return
	}
	http.ServeFile(w, r, a.updateManifestPath(channel))
}

func (a *API) handlePublicUpdateDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "edgerdp" || parts[1] != "download" || parts[3] != updatePackageName {
		writeError(w, http.StatusNotFound, "update file not found")
		return
	}
	channel := sanitizeUpdateChannel(parts[2])
	if channel == "" {
		writeError(w, http.StatusNotFound, "update file not found")
		return
	}
	http.ServeFile(w, r, a.updatePackagePath(channel))
}

func (a *API) handleUpdateAdmin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		manifest, err := a.readUpdateManifest(a.cfg.Updates.Channel)
		if err != nil {
			if os.IsNotExist(err) {
				writeJSON(w, http.StatusOK, map[string]any{
					"configured":       false,
					"channel":          a.cfg.Updates.Channel,
					"platform":         updatePlatform,
					"url":              a.updateManifestURL(a.cfg.Updates.Channel),
					"next_version":     "0.1.0",
					"signature_mode":   "hmac-sha256",
					"version_source":   "manifest-fallback",
					"signature_source": "auto",
				})
				return
			}
			a.logger.Error("read update manifest", "err", err)
			writeError(w, http.StatusInternalServerError, "read update manifest failed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":       true,
			"manifest":         manifest,
			"channel":          a.cfg.Updates.Channel,
			"platform":         updatePlatform,
			"url":              a.updateManifestURL(a.cfg.Updates.Channel),
			"next_version":     nextPatchVersion(manifest.Version),
			"signature_mode":   "hmac-sha256",
			"version_source":   "manifest-next-patch",
			"signature_source": "auto",
		})
	case http.MethodPost:
		result, err := a.saveUploadedUpdate(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		a.audit(r, "update_publish", "success", currentUser(r), "", "update", nil, "client update published", map[string]any{
			"version": result.Manifest.Version,
			"channel": result.Manifest.Channel,
			"size":    result.Manifest.Size,
		})
		writeJSON(w, http.StatusOK, result)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) saveUploadedUpdate(r *http.Request) (*updateUploadResult, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxUpdateUpload)
	if err := r.ParseMultipartForm(maxUpdateUpload); err != nil {
		return nil, fmt.Errorf("invalid upload form")
	}
	notes := strings.TrimSpace(r.FormValue("notes"))
	channel := sanitizeUpdateChannel(r.FormValue("channel"))
	if channel == "" {
		channel = a.cfg.Updates.Channel
	}
	version := strings.TrimSpace(r.FormValue("version"))
	versionSource := "manual"
	file, header, err := r.FormFile("file")
	if err != nil {
		return nil, fmt.Errorf("missing update file")
	}
	defer file.Close()
	if header.Size <= 0 {
		return nil, fmt.Errorf("empty update file")
	}
	if header.Size > maxUpdateUpload {
		return nil, fmt.Errorf("update file too large")
	}
	if err := os.MkdirAll(a.updateChannelDir(channel), 0755); err != nil {
		return nil, fmt.Errorf("create update dir failed")
	}

	tmpPath := filepath.Join(a.updateChannelDir(channel), fmt.Sprintf("upload-%d.tmp", time.Now().UnixNano()))
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return nil, fmt.Errorf("create update file failed")
	}
	hasher := sha256.New()
	size, copyErr := io.Copy(out, io.TeeReader(file, hasher))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("save update file failed")
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("close update file failed")
	}
	if size <= 0 {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("empty update file")
	}
	if version == "" {
		if detected, ok := windowsExecutableVersion(tmpPath); ok {
			version = detected
			versionSource = "exe-metadata"
		}
	}
	if version == "" {
		suggestion := a.nextUpdateVersion(channel)
		version = suggestion.Version
		versionSource = suggestion.Source
	}
	if !validUpdateVersion.MatchString(version) {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("invalid version")
	}

	targetPath := a.updatePackagePath(channel)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("publish update file failed")
	}
	manifest := UpdateManifest{
		Version:     version,
		Channel:     channel,
		Platform:    updatePlatform,
		URL:         a.updateDownloadURL(channel),
		SHA256:      hex.EncodeToString(hasher.Sum(nil)),
		Size:        size,
		Notes:       notes,
		PublishedAt: time.Now().UTC().Format(time.RFC3339),
	}
	manifest.Signature = a.signUpdateManifest(manifest)
	if err := a.writeUpdateManifest(channel, manifest); err != nil {
		return nil, err
	}
	return &updateUploadResult{
		Manifest:        manifest,
		Path:            targetPath,
		VersionSource:   versionSource,
		SignatureSource: "auto",
	}, nil
}

func (a *API) nextUpdateVersion(channel string) updateVersionSuggestion {
	manifest, err := a.readUpdateManifest(channel)
	if err != nil || manifest == nil || manifest.Version == "" {
		return updateVersionSuggestion{Version: "0.1.0", Source: "manifest-fallback"}
	}
	return updateVersionSuggestion{Version: nextPatchVersion(manifest.Version), Source: "manifest-next-patch"}
}

func nextPatchVersion(version string) string {
	version = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(version), "v"))
	if version == "" {
		return "0.1.0"
	}
	parts := strings.Split(version, ".")
	for len(parts) < 3 {
		parts = append(parts, "0")
	}
	last := parts[2]
	suffix := ""
	for i, r := range last {
		if r < '0' || r > '9' {
			suffix = last[i:]
			last = last[:i]
			break
		}
	}
	n, err := strconv.Atoi(last)
	if err != nil {
		n = 0
	}
	parts[2] = strconv.Itoa(n+1) + suffix
	return strings.Join(parts[:3], ".")
}

func (a *API) signUpdateManifest(manifest UpdateManifest) string {
	payload := strings.Join([]string{
		manifest.Version,
		manifest.Channel,
		manifest.Platform,
		manifest.URL,
		manifest.SHA256,
		strconv.FormatInt(manifest.Size, 10),
	}, "\n")
	return "hmac-sha256:" + hmacSHA256Hex(a.secret, payload)
}

func parseUpdatePath(path string) (string, string, bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 4 || parts[0] != "edgerdp" || parts[1] != "update" {
		return "", "", false
	}
	platform := strings.TrimSuffix(parts[3], ".json")
	if platform == parts[3] {
		return "", "", false
	}
	return parts[2], platform, true
}

func sanitizeUpdateChannel(value string) string {
	value = strings.Trim(strings.ToLower(strings.TrimSpace(value)), "/")
	if value == "" {
		return ""
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return ""
	}
	return value
}

func (a *API) updateChannelDir(channel string) string {
	return filepath.Join(a.cfg.Updates.Dir, channel, updatePlatform)
}

func (a *API) updateManifestPath(channel string) string {
	return filepath.Join(a.updateChannelDir(channel), updateManifestName)
}

func (a *API) updatePackagePath(channel string) string {
	return filepath.Join(a.updateChannelDir(channel), updatePackageName)
}

func (a *API) updateManifestURL(channel string) string {
	return a.cfg.WebPublicURL() + "/edgerdp/update/" + channel + "/" + updateManifestName
}

func (a *API) updateDownloadURL(channel string) string {
	return a.cfg.WebPublicURL() + "/edgerdp/download/" + channel + "/" + updatePackageName
}

func (a *API) readUpdateManifest(channel string) (*UpdateManifest, error) {
	data, err := os.ReadFile(a.updateManifestPath(channel))
	if err != nil {
		return nil, err
	}
	var manifest UpdateManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func (a *API) writeUpdateManifest(channel string, manifest UpdateManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal update manifest failed: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(a.updateManifestPath(channel), data, 0644); err != nil {
		return fmt.Errorf("write update manifest failed: %w", err)
	}
	return nil
}
