package httpapi

import (
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
)

const (
	bridgeStatusOK          = "ok"
	defaultBridgeDLQLimit   = 50
	maxBridgeDLQLimit       = 200
	maxBridgeReceiptsLimit  = 200
	queryParamLimit         = "limit"
	queryParamReceiptsLimit = "receipts_limit"
	redactedTokenValue      = "[REDACTED]"

	errMsgGETRequired     = "GET required"
	errMsgDLQReadFailed   = "failed to read bridge dead-letter queue"
	errFmtBoundedIntParam = "%s must be an integer between 1 and %d"
)

var (
	bearerAuthRedactRegex = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+`)
	telegramBotPathRegex  = regexp.MustCompile(`(?i)(/bot)\d+:[A-Za-z0-9_-]+`)
	urlUserInfoRegex      = regexp.MustCompile(`(https?://)([^:@/\s]+):([^@/\s]+)@`)
	keyValueSecretRegex   = regexp.MustCompile(`(?i)\b(token|secret|password|passwd|api[_-]?key|auth[_-]?token|signing[_-]?secret|access[_-]?token|webhook[_-]?url|authorization)\s*([=:])\s*([^\s,;"'&]+)`)

	sensitiveMetadataKeys = []string{
		"secret",
		"token",
		"password",
		"passwd",
		"authorization",
		"api_key",
		"apikey",
		"webhook",
		"credential",
	}
)

// BridgeStatusResponse describes read-only bridge telemetry without exposing any credentials or webhook URLs.
type BridgeStatusResponse struct {
	Status            string   `json:"status"`
	SecurityEnabled   bool     `json:"security_enabled"`
	EgressEnabled     bool     `json:"egress_enabled"`
	IngressChannels   []string `json:"ingress_channels"`
	EgressChannels    []string `json:"egress_channels"`
	DLQDepth          int      `json:"dlq_depth"`
	DLQPathConfigured bool     `json:"dlq_path_configured"`
}

// BridgeDLQResponse returns redacted dead-letter queue entries and pagination metadata.
type BridgeDLQResponse struct {
	Status    string                   `json:"status"`
	Entries   []bridge.DeadLetterEntry `json:"entries"`
	Total     int                      `json:"total"`
	Returned  int                      `json:"returned"`
	Truncated bool                     `json:"truncated"`
}

// BridgeMetricsResponse returns credential-redacted per-channel bridge delivery telemetry
// and optional recent delivery receipts.
type BridgeMetricsResponse struct {
	Status              string                       `json:"status"`
	Configured          bool                         `json:"configured"`
	CredentialsRedacted bool                         `json:"credentials_redacted"`
	Metrics             bridge.BridgeMetricsSnapshot `json:"metrics"`
	Receipts            []bridge.DeliveryReceipt     `json:"receipts,omitempty"`
}

func (s *Server) handleBridgeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errMsgGETRequired)
		return
	}

	dlqConfigured := s.cfg.EgressRouter != nil && s.cfg.EgressRouter.DLQPath() != ""
	dlqDepth := 0
	if dlqConfigured {
		entries, err := s.cfg.EgressRouter.ReadDLQ()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, errMsgDLQReadFailed)
			return
		}
		dlqDepth = len(entries)
	}

	resp := BridgeStatusResponse{
		Status:            bridgeStatusOK,
		SecurityEnabled:   s.cfg.BridgeSecurity != nil,
		EgressEnabled:     s.cfg.EgressRouter != nil,
		IngressChannels:   channelsToStrings(s.cfg.BridgeSecurity.ListChannels()),
		EgressChannels:    channelsToStrings(s.cfg.EgressRouter.ListChannels()),
		DLQDepth:          dlqDepth,
		DLQPathConfigured: dlqConfigured,
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleBridgeDLQ(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errMsgGETRequired)
		return
	}

	q := r.URL.Query()
	channel := strings.TrimSpace(q.Get(fieldKeyChannel))
	if err := validateSafeField(fieldKeyChannel, channel); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	channel = strings.ToLower(channel)

	limit := defaultBridgeDLQLimit
	if rawLimit := strings.TrimSpace(q.Get(queryParamLimit)); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 || n > maxBridgeDLQLimit {
			writeErr(w, http.StatusBadRequest, errfmt.Errorf("limit must be an integer between 1 and %d", maxBridgeDLQLimit).Error())
			return
		}
		limit = n
	}

	rawEntries, err := s.cfg.EgressRouter.ReadDLQ()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, errMsgDLQReadFailed)
		return
	}

	filtered := make([]bridge.DeadLetterEntry, 0, len(rawEntries))
	for _, entry := range rawEntries {
		if channel != "" && !strings.EqualFold(string(entry.Channel), channel) {
			continue
		}
		filtered = append(filtered, entry)
	}

	total := len(filtered)
	truncated := false
	if len(filtered) > limit {
		filtered = filtered[:limit]
		truncated = true
	}

	redacted := make([]bridge.DeadLetterEntry, 0, len(filtered))
	for _, entry := range filtered {
		redacted = append(redacted, redactDeadLetterEntry(entry, s.cfg.Token))
	}

	writeJSON(w, http.StatusOK, BridgeDLQResponse{
		Status:    bridgeStatusOK,
		Entries:   redacted,
		Total:     total,
		Returned:  len(redacted),
		Truncated: truncated,
	})
}

func (s *Server) handleBridgeMetrics(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}

	receiptsLimit, hasReceiptsLimit, err := parseOptionalPositiveIntParam(r, queryParamReceiptsLimit, maxBridgeReceiptsLimit)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	var (
		metrics      *bridge.BridgeMetrics
		receiptStore *bridge.DeliveryReceiptStore
	)
	if s.cfg.EgressRouter != nil {
		metrics = s.cfg.EgressRouter.BridgeMetrics()
		receiptStore = s.cfg.EgressRouter.Receipts()
		if metrics == nil && receiptStore != nil {
			metrics = receiptStore.Metrics()
		}
	}

	configured := metrics != nil || receiptStore != nil
	snap := redactMetricsSnapshot(metrics.Snapshot(), s.cfg.Token)

	var receipts []bridge.DeliveryReceipt
	if hasReceiptsLimit && receiptStore != nil {
		raw := receiptStore.Recent(receiptsLimit)
		receipts = make([]bridge.DeliveryReceipt, 0, len(raw))
		for _, rec := range raw {
			receipts = append(receipts, redactDeliveryReceipt(rec, s.cfg.Token))
		}
	}

	writeJSON(w, http.StatusOK, BridgeMetricsResponse{
		Status:              objects.ObjectStatusSuccess,
		Configured:          configured,
		CredentialsRedacted: true,
		Metrics:             snap,
		Receipts:            receipts,
	})
}

func redactMetricsSnapshot(snap bridge.BridgeMetricsSnapshot, serverToken string) bridge.BridgeMetricsSnapshot {
	snap.CredentialsRedacted = true
	snap.Totals.LastErrorSummary = redactSensitiveText(snap.Totals.LastErrorSummary, serverToken)
	if len(snap.Channels) == 0 {
		snap.Channels = []bridge.ChannelMetrics{}
		return snap
	}
	clean := make([]bridge.ChannelMetrics, len(snap.Channels))
	for i, ch := range snap.Channels {
		ch.LastErrorSummary = redactSensitiveText(ch.LastErrorSummary, serverToken)
		clean[i] = ch
	}
	snap.Channels = clean
	return snap
}

func redactDeliveryReceipt(rec bridge.DeliveryReceipt, serverToken string) bridge.DeliveryReceipt {
	clean := bridge.RedactDeliveryReceipt(rec)
	clean.Recipient = redactSensitiveText(clean.Recipient, serverToken)
	clean.ExternalMessageID = redactSensitiveText(clean.ExternalMessageID, serverToken)
	clean.ErrorSummary = redactSensitiveText(clean.ErrorSummary, serverToken)
	return clean
}

func requireGET(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errMsgGETRequired)
		return false
	}
	return true
}

func parseOptionalPositiveIntParam(r *http.Request, name string, maxVal int) (int, bool, error) {
	q := r.URL.Query()
	if !q.Has(name) {
		return 0, false, nil
	}
	raw := strings.TrimSpace(q.Get(name))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 || n > maxVal {
		return 0, false, errfmt.Errorf(errFmtBoundedIntParam, name, maxVal)
	}
	return n, true, nil
}

func channelsToStrings(channels []bridge.Channel) []string {
	out := make([]string, 0, len(channels))
	for _, ch := range channels {
		trimmed := strings.TrimSpace(string(ch))
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)
	return out
}

func redactDeadLetterEntry(entry bridge.DeadLetterEntry, serverToken string) bridge.DeadLetterEntry {
	entry.Error = redactSensitiveText(entry.Error, serverToken)
	entry.Message.Summary = redactSensitiveText(entry.Message.Summary, serverToken)
	entry.Message.Body = redactSensitiveText(entry.Message.Body, serverToken)
	if len(entry.Message.Metadata) > 0 {
		cleanMeta := make(map[string]string, len(entry.Message.Metadata))
		for k, v := range entry.Message.Metadata {
			if isSensitiveMetadataKey(k) {
				cleanMeta[k] = redactedTokenValue
				continue
			}
			cleanMeta[k] = redactSensitiveText(v, serverToken)
		}
		entry.Message.Metadata = cleanMeta
	}
	return entry
}

func isSensitiveMetadataKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, needle := range sensitiveMetadataKeys {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func redactSensitiveText(input string, extraSecrets ...string) string {
	if input == "" {
		return ""
	}
	out := secretpatterns.CombinedRegex.ReplaceAllString(input, redactedTokenValue)
	out = bearerAuthRedactRegex.ReplaceAllString(out, "$1 "+redactedTokenValue)
	out = telegramBotPathRegex.ReplaceAllString(out, "${1}"+redactedTokenValue)
	out = urlUserInfoRegex.ReplaceAllString(out, "${1}"+redactedTokenValue+":"+redactedTokenValue+"@")
	out = keyValueSecretRegex.ReplaceAllString(out, "${1}${2}"+redactedTokenValue)
	for _, secret := range extraSecrets {
		trimmed := strings.TrimSpace(secret)
		if trimmed != "" {
			out = strings.ReplaceAll(out, trimmed, redactedTokenValue)
		}
	}
	return out
}
