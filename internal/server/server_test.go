package server

import (
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	if !newer("0.1.15", "0.1.14") {
		t.Fatal("0.1.15 devia ser mais novo")
	}
	if newer("0.1.14", "0.1.14") || newer("0.1.13", "0.1.14") {
		t.Fatal("versão igual ou menor não é atualização")
	}
	if !newer("v0.2.0", "0.1.14") {
		t.Fatal("prefixo v")
	}
}

func TestDynamicEndpoint(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(`{
	  "version": "0.1.15",
	  "notes": "teste",
	  "pub_date": "2026-11-26T22:50:00-03:00",
	  "platforms": {
	    "linux-x86_64": {"signature": "sig", "url": "https://ota.example/releases/app.tar.gz"}
	  }
	}`)
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)

	res := get(h, "/linux/x86_64/0.1.14")
	if res.Code != http.StatusOK {
		t.Fatalf("update status = %d", res.Code)
	}
	same := get(h, "/linux/x86_64/0.1.15")
	if same.Code != http.StatusNoContent {
		t.Fatalf("mesma versão status = %d", same.Code)
	}
	missing := get(h, "/windows/x86_64/0.1.14")
	if missing.Code != http.StatusNoContent {
		t.Fatalf("plataforma ausente status = %d", missing.Code)
	}
	latest := get(h, "/latest.json")
	if latest.Code != http.StatusOK || latest.Body.Len() == 0 {
		t.Fatalf("latest = %d", latest.Code)
	}
}

func TestReleasePathStaysInsideDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "releases"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "releases", "app.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)
	ok := get(h, "/releases/app.txt")
	if ok.Code != http.StatusOK || ok.Body.String() != "ok" {
		t.Fatalf("arquivo = %d %q", ok.Code, ok.Body.String())
	}
	blocked := get(h, "/releases/../secret.txt")
	if blocked.Code == http.StatusOK || strings.Contains(blocked.Body.String(), "nope") {
		t.Fatalf("traversal vazou: %d %q", blocked.Code, blocked.Body.String())
	}
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	return res
}

func postPublish(t *testing.T, h http.Handler, token string, fields map[string]string, filename, content string) *httptest.ResponseRecorder {
	t.Helper()
	var body strings.Builder
	w := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if filename != "" {
		fw, err := w.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(fw, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/releases", strings.NewReader(body.String()))
	req.Header.Set("Content-Type", w.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	return res
}

func TestPublishDisabledWithoutToken(t *testing.T) {
	t.Setenv("OTA_PUBLISH_TOKEN", "")
	h := Handler(t.TempDir())
	res := postPublish(t, h, "qualquer", map[string]string{}, "", "")
	if res.Code != http.StatusNotFound {
		t.Fatalf("sem token devia ser 404, veio %d", res.Code)
	}
}

func TestPublishFrontendChannel(t *testing.T) {
	t.Setenv("OTA_PUBLISH_TOKEN", "segredo-teste")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), []byte(`{"version":"0.1.17","notes":"t","pub_date":"2026-11-27T00:00:00-03:00","platforms":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)
	base := "https://ota.example"
	res := postPublish(t, h, "segredo-teste", map[string]string{
		"channel": "frontend", "version": "0.1.17+f9", "app_version": "0.1.17",
		"notes": "teste", "base_url": base,
	}, "bundle.zip", "<html></html>")
	if res.Code != http.StatusCreated {
		t.Fatalf("publish status = %d (%s)", res.Code, res.Body.String())
	}
	m, err := load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Frontend == nil || m.Frontend.Version != "0.1.17+f9" || m.Frontend.AppVersion != "0.1.17" {
		t.Fatalf("canal frontend errado: %+v", m.Frontend)
	}
	if m.Frontend.SHA256 == "" || m.Frontend.URL != base+"/releases/OrbitraCode-frontend-0.1.17+f9.zip" {
		t.Fatalf("url/sha inválidos: %+v", m.Frontend)
	}
	if _, err := os.Stat(filepath.Join(dir, "releases", "OrbitraCode-frontend-0.1.17+f9.zip")); err != nil {
		t.Fatalf("pacote não gravado: %v", err)
	}
	if got := get(h, "/releases/OrbitraCode-frontend-0.1.17+f9.zip"); got.Code != http.StatusOK {
		t.Fatalf("download status = %d", got.Code)
	}
	bad := postPublish(t, h, "errado", map[string]string{
		"channel": "frontend", "version": "x", "app_version": "0.1.17", "base_url": base,
	}, "b.zip", "x")
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("token errado devia ser 401, veio %d", bad.Code)
	}
	evil := postPublish(t, h, "segredo-teste", map[string]string{
		"channel": "../../etc", "version": "x", "app_version": "0.1.17", "base_url": base,
	}, "b.zip", "x")
	if evil.Code != http.StatusBadRequest {
		t.Fatalf("channel inválido devia ser 400, veio %d", evil.Code)
	}
}

func TestPublishAndroidPlatform(t *testing.T) {
	t.Setenv("OTA_PUBLISH_TOKEN", "segredo-teste")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), []byte(`{"version":"0.1.17","notes":"t","pub_date":"2026-11-27T00:00:00-03:00","platforms":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir)
	res := postPublish(t, h, "segredo-teste", map[string]string{
		"channel": "android-aarch64", "version": "0.1.18",
		"notes": "novo", "base_url": "https://ota.example",
	}, "app.apk", "BINARIO")
	if res.Code != http.StatusCreated {
		t.Fatalf("publish apk status = %d (%s)", res.Code, res.Body.String())
	}
	m, err := load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.1.18" {
		t.Fatalf("versão não subiu: %+v", m.Version)
	}
	art, ok := m.Platforms["android-aarch64"]
	if !ok || art.URL == "" {
		t.Fatalf("plataforma ausente: %+v", m.Platforms)
	}
	if m.Frontend != nil {
		t.Fatalf("publish de apk não toca o canal frontend: %+v", m.Frontend)
	}
}
