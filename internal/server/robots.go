package server

import (
	_ "embed"
	"net/http"
)

// robotsTxt is the crawler policy. It is shared by the mklv services, so
// change it in all of them together.
//
//go:embed robots.txt
var robotsTxt []byte

// handleRobots serves the crawler policy.
func handleRobots(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(robotsTxt)
}
