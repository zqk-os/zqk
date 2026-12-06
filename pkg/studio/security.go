package studio

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const (
	// HeaderStudioToken carries the per-session CSRF token required on all Studio write endpoints.
	HeaderStudioToken       = "X-ZQK-Studio-Token" //nolint:gosec // G101: HTTP header name, not a credential
	studioMaxWriteBodyBytes = 1 << 20              // 1 MiB
)

func generateSessionToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is practically unreachable on supported platforms; fail loud via panic-free fallback only if needed.
		panic("studio: failed to generate session token: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// SessionToken returns the per-session CSRF token required on state-changing Studio endpoints.
func (s *Server) SessionToken() string {
	return s.sessionToken
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (s *Server) boundPort() string {
	addr := s.Addr()
	if addr == "" {
		return ""
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	return port
}

func (s *Server) isAllowedHost(hostHeader string) bool {
	raw := strings.TrimSpace(hostHeader)
	if raw == "" {
		return false
	}
	host := raw
	port := ""
	if h, p, err := net.SplitHostPort(raw); err == nil {
		host = h
		port = p
	}
	if !isLoopbackHostname(host) {
		return false
	}
	if bound := s.boundPort(); bound != "" && port != "" && port != bound {
		return false
	}
	return true
}

func (s *Server) isAllowedOrigin(originHeader string) bool {
	u, err := url.Parse(strings.TrimSpace(originHeader))
	if err != nil || u == nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if !isLoopbackHostname(u.Hostname()) {
		return false
	}
	if bound := s.boundPort(); bound != "" && u.Port() != bound {
		return false
	}
	return true
}

// ensureWriteRequest enforces method, Host, Origin, Content-Type, per-session CSRF token,
// and body size caps on all state-changing Web Studio endpoints.
func (s *Server) ensureWriteRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error": "method not allowed"}`, http.StatusMethodNotAllowed)
		return false
	}
	setNoCacheHeaders(w)
	w.Header().Set("Content-Type", "application/json")

	if !s.isAllowedHost(r.Host) {
		writeJSONError(w, http.StatusForbidden, "forbidden host header")
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !s.isAllowedOrigin(origin) {
			writeJSONError(w, http.StatusForbidden, "forbidden origin header")
			return false
		}
	}

	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(r.Header.Get("Content-Type")))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeJSONError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}

	gotToken := strings.TrimSpace(r.Header.Get(HeaderStudioToken))
	if s.sessionToken == "" || len(gotToken) != len(s.sessionToken) || subtle.ConstantTimeCompare([]byte(gotToken), []byte(s.sessionToken)) != 1 {
		writeJSONError(w, http.StatusForbidden, "invalid or missing studio session token")
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, studioMaxWriteBodyBytes)
	return true
}

func prepareReadJSON(w http.ResponseWriter, r *http.Request) bool {
	setNoCacheHeaders(w)
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, errMsgMethodNotAllowed)
		return false
	}
	return true
}

func isMaxBytesErr(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func injectStudioTokenMeta(htmlDoc, token string) string {
	if token == "" {
		return htmlDoc
	}
	metaTag := `<meta name="zqk-studio-token" content="` + token + `">`
	if idx := strings.Index(strings.ToLower(htmlDoc), "</head>"); idx >= 0 {
		return htmlDoc[:idx] + metaTag + "\n" + htmlDoc[idx:]
	}
	return metaTag + "\n" + htmlDoc
}
