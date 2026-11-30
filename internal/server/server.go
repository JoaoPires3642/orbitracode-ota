package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Manifest é o JSON que o updater do Tauri 2 compara com o app instalado.
type Manifest struct {
	Version   string              `json:"version"`
	Notes     string              `json:"notes"`
	PubDate   string              `json:"pub_date"`
	Platforms map[string]Artifact `json:"platforms"`
	Frontend  *FrontendChannel    `json:"frontend,omitempty"`
}

// FrontendChannel é o live update do bundle web (sem APK).
type FrontendChannel struct {
	Version    string `json:"version"`
	AppVersion string `json:"app_version"`
	URL        string `json:"url"`
	SHA256     string `json:"sha256"`
	Notes      string `json:"notes"`
}

// Artifact é o pacote assinado de uma plataforma (linux-x86_64, windows-x86_64, ...).
type Artifact struct {
	Signature string `json:"signature"`
	URL       string `json:"url"`
}

// Handler serve o manifesto, os arquivos em releases/ e a rota dinâmica do Tauri.
func Handler(dir string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "orbitracode-ota"})
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"service": "orbitracode-ota",
			"latest":  "/latest.json",
			"check":   "/{target}/{arch}/{current_version}",
		})
	})
	mux.HandleFunc("GET /latest.json", func(w http.ResponseWriter, r *http.Request) {
		raw, err := os.ReadFile(filepath.Join(dir, "latest.json"))
		if err != nil {
			http.Error(w, "manifesto ausente", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("GET /api/releases", func(w http.ResponseWriter, r *http.Request) {
		handleListReleases(w, dir)
	})
	mux.HandleFunc("POST /api/releases", func(w http.ResponseWriter, r *http.Request) {
		handlePublish(w, r, dir)
	})
	mux.HandleFunc("GET /{path...}", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.PathValue("path"), "/"), "/")
		if len(parts) >= 1 && parts[0] == "releases" {
			serveRelease(w, r, dir, strings.Join(parts[1:], "/"))
			return
		}
		if len(parts) != 3 {
			http.NotFound(w, r)
			return
		}
		serveUpdate(w, r, dir, parts[0], parts[1], parts[2])
	})
	return mux
}

// publishMu serializa a escrita no latest.json (leitura-modificação-escrita atômica).
var publishMu sync.Mutex

// handlePublish recebe artefatos (bundle frontend ou APK) com token Bearer.
// Sem OTA_PUBLISH_TOKEN configurado, a rota responde 404 (publicação desligada).
// Campos multipart: file, channel (frontend|android-aarch64|android-universal|...),
// version, app_version (só frontend), notes (opcional), base_url.
func handlePublish(w http.ResponseWriter, r *http.Request, dir string) {
	token := strings.TrimSpace(os.Getenv("OTA_PUBLISH_TOKEN"))
	if token == "" {
		http.NotFound(w, r)
		return
	}
	given := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer"))
	if subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
		http.Error(w, "não autorizado", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 300<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, "multipart inválido ou grande demais", http.StatusBadRequest)
		return
	}
	channel := strings.TrimSpace(r.FormValue("channel"))
	version := strings.TrimSpace(r.FormValue("version"))
	if !safeToken(channel) || !safeVersion(version) {
		http.Error(w, "channel ou version inválidos", http.StatusBadRequest)
		return
	}
	base := strings.TrimSuffix(strings.TrimSpace(r.FormValue("base_url")), "/")
	if base == "" || (!strings.HasPrefix(base, "https://") && !strings.HasPrefix(base, "http://")) {
		http.Error(w, "base_url precisa de http(s)", http.StatusBadRequest)
		return
	}
	up, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "campo file obrigatório", http.StatusBadRequest)
		return
	}
	defer up.Close()
	name := artifactFilename(channel, version, hdr.Filename)
	tmp, err := os.CreateTemp("", "ota-publish-*")
	if err != nil {
		http.Error(w, "temporário indisponível", http.StatusInternalServerError)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), up); err != nil {
		tmp.Close()
		http.Error(w, "falha ao receber o arquivo", http.StatusBadGateway)
		return
	}
	if err := tmp.Close(); err != nil {
		http.Error(w, "falha ao receber o arquivo", http.StatusBadGateway)
		return
	}
	sum := hex.EncodeToString(h.Sum(nil))
	releases := filepath.Join(dir, "releases")
	if err := os.MkdirAll(releases, 0o755); err != nil {
		http.Error(w, "volume indisponível", http.StatusInternalServerError)
		return
	}
	dest, err := safeJoin(releases, name)
	if err != nil {
		http.Error(w, "nome inválido", http.StatusBadRequest)
		return
	}
	if err := os.Rename(tmpName, dest); err != nil {
		raw, rerr := os.ReadFile(tmpName)
		if rerr != nil || os.WriteFile(dest, raw, 0o644) != nil {
			http.Error(w, "falha ao guardar o pacote", http.StatusInternalServerError)
			return
		}
	}
	notes := strings.TrimSpace(r.FormValue("notes"))
	appVer := strings.TrimSpace(r.FormValue("app_version"))
	sig := strings.TrimSpace(r.FormValue("signature"))
	url := base + "/releases/" + name
	if err := bumpManifest(dir, channel, version, appVer, url, sum, sig, notes); err != nil {
		http.Error(w, "falha ao atualizar o manifesto", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "channel": channel, "version": version, "url": url, "sha256": sum,
	})
}

// bumpManifest atualiza o canal no latest.json de forma atômica.
func bumpManifest(dir, channel, version, appVer, url, sum, sig, notes string) error {
	publishMu.Lock()
	defer publishMu.Unlock()
	m, err := load(dir)
	if err != nil {
		return err
	}
	loc, lerr := time.LoadLocation("America/Sao_Paulo")
	if lerr != nil {
		loc = time.FixedZone("BRT", -3*3600)
	}
	m.PubDate = time.Now().In(loc).Format(time.RFC3339)

	if channel == "frontend" {
		m.Frontend = &FrontendChannel{
			Version: version, AppVersion: appVer, URL: url, SHA256: sum, Notes: notes,
		}
	} else {
		if m.Platforms == nil {
			m.Platforms = map[string]Artifact{}
		}
		m.Platforms[channel] = Artifact{Signature: sig, URL: url}
		m.Version = version
		if notes != "" {
			m.Notes = notes
		}
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "latest-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, "latest.json"))
}

func serveRelease(w http.ResponseWriter, r *http.Request, dir, name string) {
	full, err := safeJoin(filepath.Join(dir, "releases"), name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, full)
}

func serveUpdate(w http.ResponseWriter, r *http.Request, dir, target, arch, current string) {
	if !safeToken(target) || !safeToken(arch) || !safeToken(current) {
		http.NotFound(w, r)
		return
	}
	manifest, err := load(dir)
	if err != nil {
		http.Error(w, "manifesto ausente", http.StatusNotFound)
		return
	}
	key := target + "-" + arch
	artifact, ok := manifest.Platforms[key]
	if (!ok || strings.TrimSpace(artifact.URL) == "") && target == "android" {
		if uni, uok := manifest.Platforms["android-universal"]; uok && strings.TrimSpace(uni.URL) != "" {
			artifact = uni
			ok = true
		}
	}
	if !ok || strings.TrimSpace(artifact.URL) == "" || !newer(manifest.Version, current) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, manifest)
}

func artifactFilename(channel, version, orig string) string {
	if channel == "frontend" {
		return fmt.Sprintf("OrbitraCode-frontend-%s.zip", version)
	}
	if strings.HasPrefix(channel, "android") {
		return fmt.Sprintf("OrbitraCode-%s.apk", version)
	}
	ext := strings.ToLower(filepath.Ext(orig))
	switch ext {
	case ".appimage", ".zip", ".gz", ".msi", ".exe", ".dmg", ".deb", ".rpm", ".apk":
		return fmt.Sprintf("OrbitraCode-%s-%s%s", channel, version, ext)
	default:
		return fmt.Sprintf("OrbitraCode-%s-%s.bin", channel, version)
	}
}

func handleListReleases(w http.ResponseWriter, dir string) {
	manifest, _ := load(dir)
	type fileEntry struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	var files []fileEntry
	if entries, err := os.ReadDir(filepath.Join(dir, "releases")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			var sz int64
			if info, ierr := e.Info(); ierr == nil {
				sz = info.Size()
			}
			files = append(files, fileEntry{Name: e.Name(), Size: sz})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":   manifest.Version,
		"pub_date":  manifest.PubDate,
		"platforms": manifest.Platforms,
		"frontend":  manifest.Frontend,
		"files":     files,
	})
}

func load(dir string) (Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "latest.json"))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, err
	}
	if m.Platforms == nil {
		m.Platforms = map[string]Artifact{}
	}
	return m, nil
}

// EnsureLayout cria a pasta de pacotes e copia o manifesto inicial se o volume ainda estiver vazio.
func EnsureLayout(dir, seedPath string) error {
	if err := os.MkdirAll(filepath.Join(dir, "releases"), 0o755); err != nil {
		return err
	}
	dest := filepath.Join(dir, "latest.json")
	if _, err := os.Stat(dest); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	in, err := os.Open(seedPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func safeJoin(root, name string) (string, error) {
	clean := path.Clean("/" + name)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || clean == "." {
		return "", errors.New("arquivo vazio")
	}
	full := filepath.Join(root, filepath.FromSlash(clean))
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("caminho inválido")
	}
	return full, nil
}

// safeVersion aceita semver com build metadata (+f123 do canal frontend).
func safeVersion(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-', r == '+':
		default:
			return false
		}
	}
	return true
}

func safeToken(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// newer diz se o manifesto é uma versão mais alta que a instalada.
func newer(latest, current string) bool {
	a := parts(latest)
	b := parts(current)
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if av != bv {
			return av > bv
		}
	}
	return false
}

func parts(v string) []int {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return []int{0}
	}
	raw := strings.Split(v, ".")
	out := make([]int, 0, len(raw))
	for _, p := range raw {
		n, err := strconv.Atoi(p)
		if err != nil {
			n = 0
		}
		out = append(out, n)
	}
	return out
}
