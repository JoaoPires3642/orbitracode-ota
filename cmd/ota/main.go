package main

import (
	"log"
	"net/http"
	"os"

	"github.com/JoaoPires3642/orbitracode-ota/internal/server"
)

func main() {
	dir := getenv("OTA_DIR", "/data")
	seed := getenv("OTA_SEED", "/opt/ota/latest.json")
	addr := getenv("OTA_ADDR", ":8080")
	if err := server.EnsureLayout(dir, seed); err != nil {
		log.Fatal(err)
	}
	log.Printf("orbitracode-ota em %s, dados em %s", addr, dir)
	if err := http.ListenAndServe(addr, server.Handler(dir)); err != nil {
		log.Fatal(err)
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
