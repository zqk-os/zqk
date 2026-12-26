package feed

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Twilio webhook signature protocol mandates HMAC-SHA1
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	bridgeTestWebhookCmdName = "test-webhook"

	bridgeFlagURL       = "url"
	bridgeFlagSecretEnv = "secret-env"
	bridgeFlagFrom      = "from"
	bridgeFlagMessage   = "message"

	probeChannelGeneric = "generic"
	probeChannelSlack   = "slack"
	probeChannelTwilio  = "twilio"

	probeDefaultFrom    = "operator"
	probeDefaultMessage = "zqk bridge probe"

	probeHeaderContentType     = "Content-Type"
	probeContentTypeJSON       = "application/json"
	probeContentTypeForm       = "application/x-www-form-urlencoded"
	probeHeaderZQKTimestamp    = bridge.HeaderZQKTimestamp
	probeHeaderZQKSignature    = bridge.HeaderZQKSignature
	probeHeaderSlackTimestamp  = bridge.HeaderSlackTimestamp
	probeHeaderSlackSignature  = bridge.HeaderSlackSignature
	probeHeaderTwilioSignature = bridge.HeaderTwilioSignature

	probeSigPrefixSHA256 = "sha256="
	probeSigPrefixSlack  = "v0="
	probeSlackVersion    = "v0"

	probeHTTPTimeout      = 10 * time.Second
	maxProbeResponseBytes = 64 * 1024
)

var bridgeProbeNow = func() time.Time { return time.Now().UTC() }

// NewBridgeTestWebhookCmd creates zqk feed bridge test-webhook.
func NewBridgeTestWebhookCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeTestWebhookCommandBuilder()
	cmd.RunE = runFeedBridgeTestWebhook
	return cmd
}

type signedWebhookProbe struct {
	Channel string
	URL     string
	Headers map[string]string
	Body    []byte
}

func runFeedBridgeTestWebhook(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		rawChannel := flags.String(cmd, bridgeFlagChannel)
		rawURL := flags.String(cmd, bridgeFlagURL)
		rawSecretEnv := flags.String(cmd, bridgeFlagSecretEnv)
		rawFrom := flags.String(cmd, bridgeFlagFrom)
		rawMessage := flags.String(cmd, bridgeFlagMessage)
		dryRunFlag := flags.Bool(cmd, bridgeFlagDryRun)
		if err := flags.Err(); err != nil {
			return err
		}

		channel, err := validateProbeChannel(rawChannel)
		if err != nil {
			return err
		}

		secretEnv := strings.TrimSpace(rawSecretEnv)
		if secretEnv == "" {
			return errfmt.Errorf("missing required --secret-env: specify environment variable name holding signing secret")
		}
		secret, ok := os.LookupEnv(secretEnv)
		if !ok || strings.TrimSpace(secret) == "" {
			return errfmt.Errorf("signing secret environment variable %q is unset or empty", secretEnv)
		}

		targetURL := strings.TrimSpace(rawURL)
		if targetURL != "" {
			if err := validateProbeURL(targetURL); err != nil {
				return err
			}
		}

		dryRun := dryRunFlag
		if targetURL == "" {
			if cmd.Flags().Changed(bridgeFlagDryRun) && !dryRunFlag {
				return errfmt.Errorf("--url is required when --dry-run=false")
			}
			dryRun = true
		}

		from := strings.TrimSpace(rawFrom)
		if from == "" {
			from = probeDefaultFrom
		}
		message := strings.TrimSpace(rawMessage)
		if message == "" {
			message = probeDefaultMessage
		}

		probe, err := buildSignedWebhookProbe(channel, targetURL, secret, from, message, bridgeProbeNow())
		if err != nil {
			return errfmt.Newf("feed bridge test-webhook").Wrap(err)
		}

		out := map[string]any{
			"channel":              probe.Channel,
			"dry_run":              dryRun,
			"secret_env":           secretEnv,
			"secret_redacted":      true,
			"credentials_redacted": true,
			"headers":              redactProbeHeaders(probe.Headers, secret),
			"body":                 scrubProbeSecret(string(probe.Body), secret),
		}
		if targetURL != "" {
			out["url"] = scrubProbeSecret(targetURL, secret)
		}

		if !dryRun {
			statusCode, latency, respBody, err := sendSignedWebhookProbe(proc.OperationContext(), probe, secret)
			if err != nil {
				return err
			}
			out["http_status"] = statusCode
			out["latency_ms"] = latency.Milliseconds()
			out["ok"] = statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices
			if respBody != "" {
				out["response_body"] = respBody
			}
		}

		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func validateProbeChannel(raw string) (string, error) {
	ch := strings.ToLower(strings.TrimSpace(raw))
	switch ch {
	case probeChannelGeneric, probeChannelSlack, probeChannelTwilio:
		return ch, nil
	default:
		return "", errfmt.Errorf("unsupported --channel %q: must be one of %s, %s, %s", raw, probeChannelGeneric, probeChannelSlack, probeChannelTwilio)
	}
}

func validateProbeURL(raw string) error {
	if strings.ContainsRune(raw, '\x00') {
		return errfmt.Errorf("invalid --url: contains NUL byte")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errfmt.Errorf("invalid --url %q", bridge.RedactString(raw))
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return errfmt.Errorf("invalid --url %q: must use http:// or https:// scheme with a host", bridge.RedactString(raw))
	}
	return nil
}

func buildSignedWebhookProbe(channel, targetURL, secret, from, message string, now time.Time) (signedWebhookProbe, error) {
	ts := strconv.FormatInt(now.UTC().Unix(), 10)
	switch channel {
	case probeChannelGeneric:
		payload := bridge.IngressMessage{
			Channel:    bridge.ChannelGeneric,
			ExternalID: "probe-" + ts,
			Text:       message,
			FromUser:   from,
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return signedWebhookProbe{}, errfmt.Newf("marshal generic probe payload").Wrap(err)
		}
		sig := computeHMACSHA256Hex(secret, ts+"."+string(body))
		return signedWebhookProbe{
			Channel: channel,
			URL:     targetURL,
			Headers: map[string]string{
				probeHeaderContentType:  probeContentTypeJSON,
				probeHeaderZQKTimestamp: ts,
				probeHeaderZQKSignature: probeSigPrefixSHA256 + sig,
			},
			Body: body,
		}, nil

	case probeChannelSlack:
		payload := map[string]any{
			"type":     "event_callback",
			"event_id": "EvProbe" + ts,
			"event": map[string]any{
				"type":    "message",
				"user":    from,
				"text":    message,
				"channel": "C_PROBE",
				"ts":      ts + ".000001",
			},
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return signedWebhookProbe{}, errfmt.Newf("marshal slack probe payload").Wrap(err)
		}
		sig := computeHMACSHA256Hex(secret, probeSlackVersion+":"+ts+":"+string(body))
		return signedWebhookProbe{
			Channel: channel,
			URL:     targetURL,
			Headers: map[string]string{
				probeHeaderContentType:    probeContentTypeJSON,
				probeHeaderSlackTimestamp: ts,
				probeHeaderSlackSignature: probeSigPrefixSlack + sig,
			},
			Body: body,
		}, nil

	case probeChannelTwilio:
		params := url.Values{}
		params.Set("Body", message)
		params.Set("From", from)
		params.Set("MessageSid", "SMprobe"+ts)
		body := []byte(params.Encode())
		sig := computeTwilioHMACSHA1Base64(secret, targetURL, params)
		return signedWebhookProbe{
			Channel: channel,
			URL:     targetURL,
			Headers: map[string]string{
				probeHeaderContentType:     probeContentTypeForm,
				probeHeaderTwilioSignature: sig,
			},
			Body: body,
		}, nil

	default:
		return signedWebhookProbe{}, errfmt.Errorf("unsupported probe channel %q", channel)
	}
}

func computeHMACSHA256Hex(secret, data string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	if _, err := mac.Write([]byte(data)); err != nil {
		return ""
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func computeTwilioHMACSHA1Base64(secret, targetURL string, params url.Values) string {
	keys := strutil.SortedStringKeys(params)

	var sb strings.Builder
	sb.WriteString(targetURL)
	for _, k := range keys {
		for _, v := range params[k] {
			sb.WriteString(k)
			sb.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(secret)) //nolint:gosec // Twilio webhook spec mandates HMAC-SHA1
	if _, err := mac.Write([]byte(sb.String())); err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func sendSignedWebhookProbe(ctx context.Context, probe signedWebhookProbe, secret string) (int, time.Duration, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, probeHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, probe.URL, bytes.NewReader(probe.Body))
	if err != nil {
		return 0, 0, "", errfmt.Errorf("build webhook probe request: %s", scrubProbeSecret(err.Error(), secret))
	}
	for k, v := range probe.Headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: probeHTTPTimeout}
	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start)
	if err != nil {
		return 0, latency, "", errfmt.Errorf("send webhook probe: %s", scrubProbeSecret(err.Error(), secret))
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeResponseBytes))
	if err != nil {
		return resp.StatusCode, latency, "", errfmt.Errorf("read webhook probe response: %s", scrubProbeSecret(err.Error(), secret))
	}
	return resp.StatusCode, latency, scrubProbeSecret(strings.TrimSpace(string(rawBody)), secret), nil
}

func scrubProbeSecret(s, secret string) string {
	out := bridge.RedactString(s)
	if secret != "" && strings.Contains(out, secret) {
		out = strings.ReplaceAll(out, secret, bridge.RedactedValue)
	}
	return out
}

func redactProbeHeaders(headers map[string]string, secret string) map[string]string {
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		out[k] = scrubProbeSecret(v, secret)
	}
	return out
}
