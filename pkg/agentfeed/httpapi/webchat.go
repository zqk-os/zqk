package httpapi

import (
	_ "embed"
	"net/http"

	"github.com/zqk-os/zqk/pkg/logging"
)

const (
	pathWebChat = "/chat"
	webChatCSP  = "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'"
)

//go:embed webchat.html
var webChatHTML []byte

func (s *Server) handleWebChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", webChatCSP)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(webChatHTML); err != nil {
		logging.LogSwallowedError(err)
	}
}
