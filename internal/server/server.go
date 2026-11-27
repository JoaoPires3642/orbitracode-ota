package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Manifest é o JSON que o updater do Tauri 2 compara com o app instalado.
type Manifest struct {
	Version   string              `json:"version"`
	Notes     string              `json:"notes"`
	PubDate   string              `json:"pub_date"`
	Platforms map[string]Artifact `json:"platforms"`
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
	if !ok || strings.TrimSpace(artifact.URL) == "" || !newer(manifest.Version, current) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, manifest)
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
