package server

import (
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
