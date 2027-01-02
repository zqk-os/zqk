package bridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6455 Sec-WebSocket-Accept requires SHA-1.
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

// DefaultDiscordGatewayURL is the canonical Discord Gateway v10 WebSocket endpoint.
const DefaultDiscordGatewayURL = "wss://gateway.discord.gg/?v=10&encoding=json"

// Discord Gateway v10 intent bitflags.
const (
	DiscordIntentGuilds         = 1 << 0
	DiscordIntentGuildMessages  = 1 << 9
	DiscordIntentDirectMessages = 1 << 12
	DiscordIntentMessageContent = 1 << 15

	// DefaultDiscordGatewayIntents enables guild, DM, and message content events.
	DefaultDiscordGatewayIntents = DiscordIntentGuilds |
		DiscordIntentGuildMessages |
		DiscordIntentDirectMessages |
		DiscordIntentMessageContent
)

// Discord Gateway v10 opcodes.
const (
	discordGatewayOpDispatch       = 0
	discordGatewayOpHeartbeat      = 1
	discordGatewayOpIdentify       = 2
	discordGatewayOpResume         = 6
	discordGatewayOpReconnect      = 7
	discordGatewayOpInvalidSession = 9
	discordGatewayOpHello          = 10
	discordGatewayOpHeartbeatACK   = 11
)

// Discord Gateway v10 dispatch event names.
const (
	discordEventReady         = "READY"
	discordEventResumed       = "RESUMED"
	discordEventMessageCreate = "MESSAGE_CREATE"
)

// Discord Gateway close codes.
const (
	discordCloseNormal            = 1000
	discordCloseInvalidSeq        = 4007
	discordCloseSessionTimedOut   = 4009
	discordCloseAuthFailed        = 4004
	discordCloseInvalidShard      = 4010
	discordCloseShardingRequired  = 4011
	discordCloseInvalidAPIVersion = 4012
	discordCloseInvalidIntents    = 4013
	discordCloseDisallowedIntents = 4014
)

// Gateway client timing, identity, and backoff defaults.
const (
	defaultGatewayDialTimeout    = 10 * time.Second
	defaultGatewayWriteTimeout   = 10 * time.Second
	defaultGatewayInitialBackoff = 1 * time.Second
	defaultGatewayMaxBackoff     = 60 * time.Second
	backoffMultiplier            = 2
	gatewayPropertiesOS          = "linux"
	gatewayPropertiesName        = "zqk-agentfeed"
	gatewayGoroutineHeartbeat    = "discord_gateway_heartbeat"
	gatewayHeartbeatPurpose      = "send Discord Gateway v10 heartbeats and detect zombie connections"
	gatewayGoroutineCtxWatch     = "discord_gateway_ctx_watch"
	gatewayCtxWatchPurpose       = "close Discord Gateway WebSocket on context cancellation"
	gatewayTokenRedacted         = "[REDACTED]"
)

// RFC 6455 WebSocket framing constants.
const (
	wsGUID               = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsSchemeWS           = "ws"
	wsSchemeWSS          = "wss"
	wsDefaultPortWS      = "80"
	wsDefaultPortWSS     = "443"
	wsNonceBytes         = 16
	wsMaskKeyBytes       = 4
	wsFinBit             = 0x80
	wsOpcodeMask         = 0x0f
	wsMaskBit            = 0x80
	wsLenMask            = 0x7f
	wsLen16Marker        = 126
	wsLen64Marker        = 127
	wsHeaderMinBytes     = 2
	wsHeader16Bytes      = 2
	wsHeader64Bytes      = 8
	wsCloseCodeBytes     = 2
	wsOpContinuation     = 0x0
	wsOpText             = 0x1
	wsOpBinary           = 0x2
	wsOpClose            = 0x8
	wsOpPing             = 0x9
	wsOpPong             = 0xA
	wsControlMaxPayload  = 125
	maxGatewayFrameBytes = 4 * 1024 * 1024
)

var (
	errGatewayReconnect      = errfmt.Errorf("discord gateway requested reconnect")
	errGatewayInvalidSession = errfmt.Errorf("discord gateway invalid session")
	errGatewayHeartbeatACK   = errfmt.Errorf("discord gateway heartbeat ACK timeout")
	errGatewayFatalClose     = errfmt.Errorf("discord gateway fatal close")
)

// DiscordGatewayConfig configures the Discord Gateway v10 WebSocket ingress client.
type DiscordGatewayConfig struct {
	BotToken          string
	GatewayURL        string
	Intents           int
	AllowedGuildIDs   []string
	AllowedChannelIDs []string
	SecurityGate      *SecurityGate
	ProjectRoot       string
	OnMessage         func(context.Context, IngressMessage) error
	DialTimeout       time.Duration
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	JitterFn          func(time.Duration) time.Duration
}

// DiscordGatewayState exposes a snapshot of the gateway client's session state.
type DiscordGatewayState struct {
	SessionID        string
	ResumeGatewayURL string
	SelfBotUserID    string
	Sequence         int64
}

// DiscordGatewayProbeResult reports the outcome of a single Discord Gateway v10
// Hello -> Identify -> READY handshake probe.
type DiscordGatewayProbeResult struct {
	Reachable         bool          `json:"reachable"`
	GatewayURL        string        `json:"gateway_url"`
	SelfBotUserID     string        `json:"self_bot_user_id,omitempty"`
	SessionID         string        `json:"session_id,omitempty"`
	HeartbeatInterval time.Duration `json:"heartbeat_interval_ns,omitempty"`
	Intents           int           `json:"intents"`
	Latency           time.Duration `json:"latency_ns,omitempty"`
}

// ProbeDiscordGateway connects to Discord Gateway v10, awaits Hello, sends Identify
// with the configured intents, and waits for READY (or a fatal close code such as
// 4004 auth failure or 4014 disallowed intents), then closes the socket cleanly.
func ProbeDiscordGateway(ctx context.Context, botToken, gatewayURL string, intents int) (DiscordGatewayProbeResult, error) {
	token := strings.TrimSpace(botToken)
	if token == "" {
		return DiscordGatewayProbeResult{}, errfmt.Errorf("discord gateway probe: bot token is required")
	}
	gwURL := strings.TrimSpace(gatewayURL)
	if gwURL == "" {
		gwURL = DefaultDiscordGatewayURL
	}
	if err := validateGatewayURL(gwURL); err != nil {
		return DiscordGatewayProbeResult{}, redactTokenError(err, token)
	}
	if intents <= 0 {
		intents = DefaultDiscordGatewayIntents
	}
	if ctx == nil {
		ctx = context.Background()
	}

	probeCtx, cancel := context.WithTimeout(ctx, defaultGatewayDialTimeout)
	defer cancel()

	started := time.Now()
	ws, err := dialWebSocket(probeCtx, gwURL, defaultGatewayDialTimeout)
	if err != nil {
		return DiscordGatewayProbeResult{}, redactTokenError(err, token)
	}
	defer func() {
		if closeErr := ws.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	var watchWG sync.WaitGroup
	doneCh := make(chan struct{})
	goroutinelabels.NewGoroutine(gatewayGoroutineCtxWatch, gatewayCtxWatchPurpose).
		WithWaitGroup(&watchWG).
		StartSimple(func() {
			select {
			case <-probeCtx.Done():
				if closeErr := ws.Close(); closeErr != nil {
					logging.LogSwallowedError(closeErr)
				}
			case <-doneCh:
			}
		})
	defer func() {
		close(doneCh)
		watchWG.Wait()
	}()

	client := &DiscordGatewayClient{
		botToken:   token,
		gatewayURL: gwURL,
		intents:    intents,
	}
	heartbeatInterval, err := client.awaitHello(probeCtx, ws)
	if err != nil {
		return DiscordGatewayProbeResult{}, redactTokenError(err, token)
	}
	if err := client.sendHandshake(ws); err != nil {
		return DiscordGatewayProbeResult{}, redactTokenError(err, token)
	}

	for {
		raw, err := ws.readMessage()
		if err != nil {
			return DiscordGatewayProbeResult{}, redactTokenError(client.classifyReadError(err), token)
		}
		var frame gatewayPayload
		if err := json.Unmarshal(raw, &frame); err != nil {
			return DiscordGatewayProbeResult{}, errfmt.Newf("discord gateway probe payload").Wrap(err)
		}
		if frame.Op == discordGatewayOpDispatch && frame.T == discordEventReady {
			var ready gatewayReadyData
			if err := json.Unmarshal(frame.D, &ready); err != nil {
				return DiscordGatewayProbeResult{}, errfmt.Newf("discord gateway probe READY payload").Wrap(err)
			}
			var botID string
			if ready.User != nil {
				botID = strings.TrimSpace(ready.User.ID)
			}
			if closeErr := ws.writeClose(discordCloseNormal, "probe complete"); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
			return DiscordGatewayProbeResult{
				Reachable:         true,
				GatewayURL:        gwURL,
				SelfBotUserID:     botID,
				SessionID:         strings.TrimSpace(ready.SessionID),
				HeartbeatInterval: heartbeatInterval,
				Intents:           intents,
				Latency:           time.Since(started),
			}, nil
		}
		if frame.Op == discordGatewayOpInvalidSession {
			return DiscordGatewayProbeResult{}, errfmt.Errorf("discord gateway probe received invalid session")
		}
	}
}

// DiscordGatewayClient maintains a persistent Discord Gateway v10 WebSocket session
// with Hello/Identify/Heartbeat/Resume lifecycle and fail-closed MESSAGE_CREATE filtering.
type DiscordGatewayClient struct {
	botToken          string
	gatewayURL        string
	intents           int
	allowedGuildIDs   map[string]struct{}
	allowedChannelIDs map[string]struct{}
	securityGate      *SecurityGate
	projectRoot       string
	onMessage         func(context.Context, IngressMessage) error
	dialTimeout       time.Duration
	initialBackoff    time.Duration
	maxBackoff        time.Duration
	jitterFn          func(time.Duration) time.Duration

	mu               sync.RWMutex
	sessionID        string
	resumeGatewayURL string
	selfBotUserID    string
	seq              int64
	hasSeq           bool
}

// NewDiscordGateway is an alias for NewDiscordGatewayClient.
func NewDiscordGateway(cfg DiscordGatewayConfig) (*DiscordGatewayClient, error) {
	return NewDiscordGatewayClient(cfg)
}

// NewDiscordGatewayClient validates cfg and constructs a DiscordGatewayClient.
func NewDiscordGatewayClient(cfg DiscordGatewayConfig) (*DiscordGatewayClient, error) {
	token := strings.TrimSpace(cfg.BotToken)
	if token == "" {
		return nil, errfmt.Errorf("discord gateway: bot token is required")
	}
	gwURL := strings.TrimSpace(cfg.GatewayURL)
	if gwURL == "" {
		gwURL = DefaultDiscordGatewayURL
	}
	if err := validateGatewayURL(gwURL); err != nil {
		return nil, redactTokenError(err, token)
	}
	intents := cfg.Intents
	if intents <= 0 {
		intents = DefaultDiscordGatewayIntents
	}
	if cfg.OnMessage == nil && strings.TrimSpace(cfg.ProjectRoot) == "" {
		return nil, errfmt.Errorf("discord gateway: OnMessage callback or ProjectRoot is required")
	}

	dialTimeout := cfg.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultGatewayDialTimeout
	}
	initialBackoff := cfg.InitialBackoff
	if initialBackoff <= 0 {
		initialBackoff = defaultGatewayInitialBackoff
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultGatewayMaxBackoff
	}
	if maxBackoff < initialBackoff {
		maxBackoff = initialBackoff
	}
	jitterFn := cfg.JitterFn
	if jitterFn == nil {
		jitterFn = cryptoRandomJitter
	}

	return &DiscordGatewayClient{
		botToken:          token,
		gatewayURL:        gwURL,
		intents:           intents,
		allowedGuildIDs:   toStringSet(cfg.AllowedGuildIDs),
		allowedChannelIDs: toStringSet(cfg.AllowedChannelIDs),
		securityGate:      cfg.SecurityGate,
		projectRoot:       strings.TrimSpace(cfg.ProjectRoot),
		onMessage:         cfg.OnMessage,
		dialTimeout:       dialTimeout,
		initialBackoff:    initialBackoff,
		maxBackoff:        maxBackoff,
		jitterFn:          jitterFn,
	}, nil
}

// State returns a thread-safe snapshot of the current gateway session metadata.
func (c *DiscordGatewayClient) State() DiscordGatewayState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return DiscordGatewayState{
		SessionID:        c.sessionID,
		ResumeGatewayURL: c.resumeGatewayURL,
		SelfBotUserID:    c.selfBotUserID,
		Sequence:         c.seq,
	}
}

// Run connects to the Discord Gateway and processes events until ctx is canceled
// or a non-recoverable Discord close/authentication error occurs.
func (c *DiscordGatewayClient) Run(ctx context.Context) error {
	backoff := c.initialBackoff
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		resumedOK, err := c.runSession(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errGatewayFatalClose) {
			return redactTokenError(err, c.botToken)
		}
		if resumedOK {
			backoff = c.initialBackoff
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = nextBackoff(backoff, c.maxBackoff)
	}
}

func (c *DiscordGatewayClient) runSession(ctx context.Context) (bool, error) {
	dialTarget := c.currentDialURL()
	ws, err := dialWebSocket(ctx, dialTarget, c.dialTimeout)
	if err != nil {
		return false, redactTokenError(err, c.botToken)
	}
	defer func() {
		if closeErr := ws.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()

	var watchWG sync.WaitGroup
	goroutinelabels.NewGoroutine(gatewayGoroutineCtxWatch, gatewayCtxWatchPurpose).
		WithWaitGroup(&watchWG).
		StartSimple(func() {
			<-sessionCtx.Done()
			if closeErr := ws.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
		})
	defer watchWG.Wait()

	heartbeatInterval, err := c.awaitHello(sessionCtx, ws)
	if err != nil {
		return false, redactTokenError(err, c.botToken)
	}

	if err := c.sendHandshake(ws); err != nil {
		return false, redactTokenError(err, c.botToken)
	}

	var ackMu sync.Mutex
	awaitingACK := false
	setAwaitingACK := func(v bool) {
		ackMu.Lock()
		awaitingACK = v
		ackMu.Unlock()
	}
	isAwaitingACK := func() bool {
		ackMu.Lock()
		defer ackMu.Unlock()
		return awaitingACK
	}

	var hbWG sync.WaitGroup
	goroutinelabels.NewGoroutine(gatewayGoroutineHeartbeat, gatewayHeartbeatPurpose).
		WithWaitGroup(&hbWG).
		StartSimple(func() {
			c.runHeartbeatLoop(sessionCtx, ws, heartbeatInterval, isAwaitingACK, setAwaitingACK)
		})
	defer func() {
		cancelSession()
		hbWG.Wait()
	}()

	return c.readLoop(sessionCtx, ws, setAwaitingACK)
}

func (c *DiscordGatewayClient) readLoop(
	ctx context.Context,
	ws *wsConn,
	setAwaitingACK func(bool),
) (bool, error) {
	sessionActive := false
	for {
		raw, err := ws.readMessage()
		if err != nil {
			return sessionActive, c.classifyReadError(err)
		}

		var frame gatewayPayload
		if err := json.Unmarshal(raw, &frame); err != nil {
			return sessionActive, errfmt.Newf("discord gateway payload").Wrap(err)
		}
		if frame.S != nil {
			c.setSequence(*frame.S)
		}

		switch frame.Op {
		case discordGatewayOpDispatch:
			readyOrResumed, err := c.handleDispatch(ctx, frame.T, frame.D)
			if err != nil {
				return sessionActive, err
			}
			if readyOrResumed {
				sessionActive = true
			}
		case discordGatewayOpHeartbeat:
			if err := c.sendHeartbeat(ws); err != nil {
				return sessionActive, err
			}
		case discordGatewayOpHeartbeatACK:
			setAwaitingACK(false)
		case discordGatewayOpReconnect:
			if err := ws.writeClose(discordCloseNormal, "reconnect requested"); err != nil {
				logging.LogSwallowedError(err)
			}
			return sessionActive, errGatewayReconnect
		case discordGatewayOpInvalidSession:
			var resumable bool
			if len(frame.D) > 0 {
				if unmarshalErr := json.Unmarshal(frame.D, &resumable); unmarshalErr != nil {
					resumable = false
				}
			}
			if !resumable {
				c.clearSessionState()
			}
			return sessionActive, errGatewayInvalidSession
		}
	}
}

func (c *DiscordGatewayClient) classifyReadError(err error) error {
	var closeErr *wsCloseError
	if !errors.As(err, &closeErr) {
		return err
	}
	switch closeErr.Code {
	case discordCloseAuthFailed,
		discordCloseInvalidShard,
		discordCloseShardingRequired,
		discordCloseInvalidAPIVersion,
		discordCloseInvalidIntents,
		discordCloseDisallowedIntents:
		return errfmt.Newf("discord gateway closed with code %d: %s", closeErr.Code, closeErr.Reason).
			Wrap(errGatewayFatalClose)
	case discordCloseInvalidSeq, discordCloseSessionTimedOut:
		c.clearSessionState()
		return err
	default:
		return err
	}
}

func (c *DiscordGatewayClient) awaitHello(ctx context.Context, ws *wsConn) (time.Duration, error) {
	for {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		raw, err := ws.readMessage()
		if err != nil {
			return 0, err
		}
		var frame gatewayPayload
		if err := json.Unmarshal(raw, &frame); err != nil {
			return 0, errfmt.Newf("discord gateway hello payload").Wrap(err)
		}
		if frame.Op != discordGatewayOpHello {
			continue
		}
		var hello gatewayHelloData
		if err := json.Unmarshal(frame.D, &hello); err != nil {
			return 0, errfmt.Newf("discord gateway hello data").Wrap(err)
		}
		if hello.HeartbeatInterval <= 0 {
			return 0, errfmt.Errorf("discord gateway invalid heartbeat_interval: %d", hello.HeartbeatInterval)
		}
		return time.Duration(hello.HeartbeatInterval) * time.Millisecond, nil
	}
}

func (c *DiscordGatewayClient) sendHandshake(ws *wsConn) error {
	c.mu.RLock()
	sessionID := c.sessionID
	resumeURL := c.resumeGatewayURL
	seq := c.seq
	c.mu.RUnlock()

	if sessionID != "" && resumeURL != "" {
		return ws.writeJSON(gatewayOutbound{
			Op: discordGatewayOpResume,
			D: gatewayResumeData{
				Token:     c.botToken,
				SessionID: sessionID,
				Seq:       seq,
			},
		})
	}

	return ws.writeJSON(gatewayOutbound{
		Op: discordGatewayOpIdentify,
		D: gatewayIdentifyData{
			Token:   c.botToken,
			Intents: c.intents,
			Properties: gatewayIdentifyProps{
				OS:      gatewayPropertiesOS,
				Browser: gatewayPropertiesName,
				Device:  gatewayPropertiesName,
			},
		},
	})
}

func (c *DiscordGatewayClient) runHeartbeatLoop(
	ctx context.Context,
	ws *wsConn,
	interval time.Duration,
	isAwaitingACK func() bool,
	setAwaitingACK func(bool),
) {
	initialDelay := c.jitterFn(interval)
	if initialDelay > 0 {
		timer := time.NewTimer(initialDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}

	if !c.pulseHeartbeat(ws, isAwaitingACK, setAwaitingACK) {
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !c.pulseHeartbeat(ws, isAwaitingACK, setAwaitingACK) {
				return
			}
		}
	}
}

func (c *DiscordGatewayClient) pulseHeartbeat(
	ws *wsConn,
	isAwaitingACK func() bool,
	setAwaitingACK func(bool),
) bool {
	if isAwaitingACK() {
		if closeErr := ws.writeClose(discordCloseNormal, errGatewayHeartbeatACK.Error()); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		if closeErr := ws.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return false
	}
	setAwaitingACK(true)
	if err := c.sendHeartbeat(ws); err != nil {
		if closeErr := ws.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return false
	}
	return true
}

func (c *DiscordGatewayClient) sendHeartbeat(ws *wsConn) error {
	c.mu.RLock()
	hasSeq := c.hasSeq
	seq := c.seq
	c.mu.RUnlock()

	var d any
	if hasSeq {
		d = seq
	}
	return ws.writeJSON(gatewayOutbound{
		Op: discordGatewayOpHeartbeat,
		D:  d,
	})
}

func (c *DiscordGatewayClient) handleDispatch(ctx context.Context, eventName string, data json.RawMessage) (bool, error) {
	switch eventName {
	case discordEventReady:
		var ready gatewayReadyData
		if err := json.Unmarshal(data, &ready); err != nil {
			return false, errfmt.Newf("discord gateway READY payload").Wrap(err)
		}
		c.mu.Lock()
		c.sessionID = strings.TrimSpace(ready.SessionID)
		c.resumeGatewayURL = strings.TrimSpace(ready.ResumeGatewayURL)
		if ready.User != nil {
			c.selfBotUserID = strings.TrimSpace(ready.User.ID)
		}
		c.mu.Unlock()
		return true, nil

	case discordEventResumed:
		return true, nil

	case discordEventMessageCreate:
		return false, c.handleMessageCreate(ctx, data)

	default:
		return false, nil
	}
}

func (c *DiscordGatewayClient) handleMessageCreate(ctx context.Context, data json.RawMessage) error {
	var payload gatewayMessageCreate
	if err := json.Unmarshal(data, &payload); err != nil {
		return errfmt.Newf("discord gateway MESSAGE_CREATE payload").Wrap(err)
	}

	if c.shouldIgnoreMessage(&payload) {
		return nil
	}

	text := strings.TrimSpace(payload.Content)
	if text == "" {
		return nil
	}

	senderID := extractGatewaySenderID(&payload)
	if senderID == "" {
		return nil
	}

	var agentID string
	if c.securityGate != nil {
		binding, err := c.securityGate.ResolveSender(ChannelDiscord, senderID)
		if err != nil {
			logging.LogSwallowedError(err)
			return nil //nolint:nilerr // Unauthorized senders are dropped fail-closed without disconnecting the gateway.
		}
		agentID = strings.TrimSpace(binding.AgentID)
	}

	msg := buildGatewayIngressMessage(&payload, senderID, text, agentID)
	return c.dispatchIngressMessage(ctx, msg)
}

func (c *DiscordGatewayClient) shouldIgnoreMessage(p *gatewayMessageCreate) bool {
	if p.Author == nil || p.Author.Bot {
		return true
	}
	c.mu.RLock()
	selfID := c.selfBotUserID
	c.mu.RUnlock()
	if selfID != "" && strings.TrimSpace(p.Author.ID) == selfID {
		return true
	}
	if len(c.allowedGuildIDs) > 0 {
		if _, ok := c.allowedGuildIDs[strings.TrimSpace(p.GuildID)]; !ok {
			return true
		}
	}
	if len(c.allowedChannelIDs) > 0 {
		if _, ok := c.allowedChannelIDs[strings.TrimSpace(p.ChannelID)]; !ok {
			return true
		}
	}
	return false
}

func (c *DiscordGatewayClient) dispatchIngressMessage(ctx context.Context, msg IngressMessage) error {
	if c.onMessage != nil {
		return c.onMessage(ctx, msg)
	}
	steerIn, err := ToSteerInput(c.projectRoot, msg)
	if err != nil {
		return err
	}
	_, err = agentfeed.AppendEvent(steerIn)
	return err
}

func (c *DiscordGatewayClient) currentDialURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.sessionID != "" && c.resumeGatewayURL != "" {
		return c.resumeGatewayURL
	}
	return c.gatewayURL
}

func (c *DiscordGatewayClient) setSequence(seq int64) {
	c.mu.Lock()
	c.seq = seq
	c.hasSeq = true
	c.mu.Unlock()
}

func (c *DiscordGatewayClient) clearSessionState() {
	c.mu.Lock()
	c.sessionID = ""
	c.resumeGatewayURL = ""
	c.seq = 0
	c.hasSeq = false
	c.mu.Unlock()
}

func buildGatewayIngressMessage(
	p *gatewayMessageCreate,
	senderID, text, agentID string,
) IngressMessage {
	meta := map[string]string{
		MetaKeyDiscordInteractionType: DiscordInteractionKindMessage,
	}
	if chID := strings.TrimSpace(p.ChannelID); chID != "" {
		meta[MetaKeyDiscordChannelID] = chID
	}
	if gID := strings.TrimSpace(p.GuildID); gID != "" {
		meta[MetaKeyDiscordGuildID] = gID
	}
	var nestedThreadID, refMsgID string
	if p.Thread != nil {
		nestedThreadID = strings.TrimSpace(p.Thread.ID)
	}
	if thID := firstNonEmpty(p.ThreadID, nestedThreadID); thID != "" {
		meta[MetaKeyDiscordThreadID] = thID
	}
	if p.MessageReference != nil {
		refMsgID = strings.TrimSpace(p.MessageReference.MessageID)
		if refMsgID != "" {
			meta[MetaKeyDiscordMessageReference] = refMsgID
		}
	}
	threadID := firstNonEmpty(p.ThreadID, nestedThreadID, refMsgID, p.ChannelID)
	return IngressMessage{
		Channel:    ChannelDiscord,
		ExternalID: strings.TrimSpace(p.ID),
		Text:       text,
		FromUser:   senderID,
		ThreadID:   threadID,
		AgentID:    agentID,
		Metadata:   meta,
	}
}

func extractGatewaySenderID(p *gatewayMessageCreate) string {
	if p.Author == nil {
		return ""
	}
	return firstNonEmpty(p.Author.ID, p.Author.Username)
}

func validateGatewayURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errfmt.Newf("discord gateway invalid url").Wrap(err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != wsSchemeWSS && scheme != wsSchemeWS {
		return errfmt.Errorf("discord gateway unsupported scheme %q (expected ws or wss)", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return errfmt.Errorf("discord gateway url missing host")
	}
	return nil
}

func toStringSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

func nextBackoff(current, maxBackoff time.Duration) time.Duration {
	next := current * backoffMultiplier
	if next > maxBackoff || next <= 0 {
		return maxBackoff
	}
	return next
}

func cryptoRandomJitter(interval time.Duration) time.Duration {
	if interval <= 1 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(interval)))
	if err != nil {
		return interval / backoffMultiplier
	}
	return time.Duration(n.Int64())
}

func redactTokenError(err error, token string) error {
	if err == nil || token == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, token) {
		return err
	}
	redacted := strings.ReplaceAll(msg, token, gatewayTokenRedacted)
	if errors.Is(err, errGatewayFatalClose) {
		return errfmt.Newf("%s", redacted).Wrap(errGatewayFatalClose)
	}
	return errfmt.Errorf("%s", redacted)
}

// Discord Gateway v10 wire structs.

type gatewayPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d,omitempty"`
	S  *int64          `json:"s,omitempty"`
	T  string          `json:"t,omitempty"`
}

type gatewayOutbound struct {
	Op int `json:"op"`
	D  any `json:"d"`
}

type gatewayHelloData struct {
	HeartbeatInterval int `json:"heartbeat_interval"`
}

type gatewayIdentifyProps struct {
	OS      string `json:"os"`
	Browser string `json:"browser"`
	Device  string `json:"device"`
}

type gatewayIdentifyData struct {
	Token      string               `json:"token"`
	Intents    int                  `json:"intents"`
	Properties gatewayIdentifyProps `json:"properties"`
}

type gatewayResumeData struct {
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
}

type gatewayReadyData struct {
	SessionID        string           `json:"session_id"`
	ResumeGatewayURL string           `json:"resume_gateway_url"`
	User             *gatewayUserInfo `json:"user"`
}

type gatewayUserInfo struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Bot      bool   `json:"bot"`
}

type gatewayMessageCreate struct {
	ID               string                   `json:"id"`
	ChannelID        string                   `json:"channel_id"`
	ThreadID         string                   `json:"thread_id"`
	GuildID          string                   `json:"guild_id"`
	Content          string                   `json:"content"`
	Author           *gatewayUserInfo         `json:"author"`
	Thread           *discordThread           `json:"thread"`
	MessageReference *discordMessageReference `json:"message_reference"`
}

// Minimal RFC 6455 WebSocket client.

type wsCloseError struct {
	Code   uint16
	Reason string
}

func (e *wsCloseError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("websocket closed (%d)", e.Code)
	}
	return fmt.Sprintf("websocket closed (%d): %s", e.Code, e.Reason)
}

type wsConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
	closeMu sync.Mutex
	closed  bool
}

func dialWebSocket(ctx context.Context, rawURL string, timeout time.Duration) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, errfmt.Newf("websocket parse url").Wrap(err)
	}
	hostPort, serverName, useTLS, err := resolveWebSocketAddr(u)
	if err != nil {
		return nil, err
	}

	dialer := &net.Dialer{Timeout: timeout}
	rawConn, err := dialer.DialContext(ctx, "tcp", hostPort)
	if err != nil {
		return nil, errfmt.Newf("websocket dial").Wrap(err)
	}

	conn := rawConn
	if useTLS {
		tlsConn := tls.Client(rawConn, &tls.Config{
			ServerName: serverName,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			if closeErr := rawConn.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
			return nil, errfmt.Newf("websocket tls handshake").Wrap(err)
		}
		conn = tlsConn
	}

	ws := &wsConn{
		conn: conn,
		br:   bufio.NewReader(conn),
	}
	if err := ws.performHandshake(ctx, u); err != nil {
		if closeErr := ws.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
		return nil, err
	}
	return ws, nil
}

func resolveWebSocketAddr(u *url.URL) (hostPort, serverName string, useTLS bool, err error) {
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case wsSchemeWSS:
		useTLS = true
	case wsSchemeWS:
		useTLS = false
	default:
		return "", "", false, errfmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}

	hostname := u.Hostname()
	port := u.Port()
	if port == "" {
		if useTLS {
			port = wsDefaultPortWSS
		} else {
			port = wsDefaultPortWS
		}
	}
	return net.JoinHostPort(hostname, port), hostname, useTLS, nil
}

func (w *wsConn) performHandshake(ctx context.Context, u *url.URL) error {
	nonce := make([]byte, wsNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return errfmt.Newf("websocket key generation").Wrap(err)
	}
	secKey := base64.StdEncoding.EncodeToString(nonce)

	reqURI := u.RequestURI()
	if reqURI == "" {
		reqURI = "/"
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "GET %s HTTP/1.1\r\n", reqURI)
	fmt.Fprintf(&buf, "Host: %s\r\n", u.Host)
	buf.WriteString("Upgrade: websocket\r\n")
	buf.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&buf, "Sec-WebSocket-Key: %s\r\n", secKey)
	buf.WriteString("Sec-WebSocket-Version: 13\r\n\r\n")

	if deadline, ok := ctx.Deadline(); ok {
		if err := w.conn.SetDeadline(deadline); err != nil {
			logging.LogSwallowedError(err)
		}
		defer func() {
			if err := w.conn.SetDeadline(time.Time{}); err != nil {
				logging.LogSwallowedError(err)
			}
		}()
	}

	if _, err := w.conn.Write(buf.Bytes()); err != nil {
		return errfmt.Newf("websocket handshake write").Wrap(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return errfmt.Newf("websocket handshake request").Wrap(err)
	}
	resp, err := http.ReadResponse(w.br, req)
	if err != nil {
		return errfmt.Newf("websocket handshake response").Wrap(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return errfmt.Errorf("websocket handshake failed: status %d", resp.StatusCode)
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		return errfmt.Errorf("websocket handshake missing Upgrade header")
	}
	expectedAccept := computeWebSocketAccept(secKey)
	if resp.Header.Get("Sec-WebSocket-Accept") != expectedAccept {
		return errfmt.Errorf("websocket handshake invalid Sec-WebSocket-Accept")
	}
	return nil
}

func computeWebSocketAccept(secKey string) string {
	sum := sha1.Sum([]byte(secKey + wsGUID)) //nolint:gosec // RFC 6455 handshake digest.
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (w *wsConn) Close() error {
	w.closeMu.Lock()
	if w.closed {
		w.closeMu.Unlock()
		return nil
	}
	w.closed = true
	w.closeMu.Unlock()
	return w.conn.Close()
}

func (w *wsConn) readMessage() ([]byte, error) {
	var msg bytes.Buffer
	var expectingCont bool
	for {
		fin, opcode, payload, err := w.readFrame()
		if err != nil {
			return nil, err
		}

		switch opcode {
		case wsOpPing:
			if err := w.writeFrame(wsOpPong, payload); err != nil {
				return nil, err
			}
			continue
		case wsOpPong:
			continue
		case wsOpClose:
			code, reason := parseClosePayload(payload)
			if closeErr := w.writeClose(code, reason); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
			return nil, &wsCloseError{Code: code, Reason: reason}
		case wsOpText, wsOpBinary:
			if expectingCont {
				return nil, errfmt.Errorf("websocket unexpected data frame during continuation")
			}
			expectingCont = true
		case wsOpContinuation:
			if !expectingCont {
				return nil, errfmt.Errorf("websocket unexpected continuation frame")
			}
		default:
			return nil, errfmt.Errorf("websocket unsupported opcode %d", opcode)
		}

		if msg.Len()+len(payload) > maxGatewayFrameBytes {
			return nil, errfmt.Errorf("websocket message exceeds max size (%d bytes)", maxGatewayFrameBytes)
		}
		msg.Write(payload)
		if fin {
			return msg.Bytes(), nil
		}
	}
}

func (w *wsConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [wsHeaderMinBytes]byte
	if _, err := io.ReadFull(w.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&wsFinBit != 0
	opcode = hdr[0] & wsOpcodeMask
	masked := hdr[1]&wsMaskBit != 0
	length := uint64(hdr[1] & wsLenMask)

	switch length {
	case wsLen16Marker:
		var ext [wsHeader16Bytes]byte
		if _, err := io.ReadFull(w.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case wsLen64Marker:
		var ext [wsHeader64Bytes]byte
		if _, err := io.ReadFull(w.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}

	if length > maxGatewayFrameBytes {
		return false, 0, nil, errfmt.Errorf("websocket frame exceeds max size (%d bytes)", maxGatewayFrameBytes)
	}

	var maskKey [wsMaskKeyBytes]byte
	if masked {
		if _, err := io.ReadFull(w.br, maskKey[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload = make([]byte, int(length))
	if _, err := io.ReadFull(w.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		applyWebSocketMask(payload, maskKey)
	}
	return fin, opcode, payload, nil
}

func (w *wsConn) writeJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return errfmt.Newf("websocket marshal json").Wrap(err)
	}
	return w.writeFrame(wsOpText, raw)
}

func (w *wsConn) writeClose(code uint16, reason string) error {
	if code == 0 {
		code = discordCloseNormal
	}
	reasonBytes := []byte(reason)
	maxReason := wsControlMaxPayload - wsCloseCodeBytes
	if len(reasonBytes) > maxReason {
		reasonBytes = reasonBytes[:maxReason]
	}
	var payload bytes.Buffer
	var codeBuf [wsCloseCodeBytes]byte
	binary.BigEndian.PutUint16(codeBuf[:], code)
	payload.Write(codeBuf[:])
	payload.Write(reasonBytes)
	return w.writeFrame(wsOpClose, payload.Bytes())
}

func (w *wsConn) writeFrame(opcode byte, payload []byte) error {
	if len(payload) > maxGatewayFrameBytes {
		return errfmt.Errorf("websocket outbound frame exceeds max size")
	}

	var maskKey [wsMaskKeyBytes]byte
	if _, err := rand.Read(maskKey[:]); err != nil {
		return errfmt.Newf("websocket mask key").Wrap(err)
	}

	var hdr bytes.Buffer
	hdr.WriteByte(wsFinBit | (opcode & wsOpcodeMask))

	n := len(payload)
	switch {
	case n < wsLen16Marker:
		hdr.WriteByte(wsMaskBit | byte(n))
	case n <= int(^uint16(0)):
		hdr.WriteByte(wsMaskBit | wsLen16Marker)
		var ext [wsHeader16Bytes]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		hdr.Write(ext[:])
	default:
		hdr.WriteByte(wsMaskBit | wsLen64Marker)
		var ext [wsHeader64Bytes]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr.Write(ext[:])
	}
	hdr.Write(maskKey[:])

	masked := make([]byte, n)
	copy(masked, payload)
	applyWebSocketMask(masked, maskKey)

	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if err := w.conn.SetWriteDeadline(time.Now().Add(defaultGatewayWriteTimeout)); err != nil {
		logging.LogSwallowedError(err)
	}
	if _, err := w.conn.Write(hdr.Bytes()); err != nil {
		return err
	}
	if len(masked) > 0 {
		if _, err := w.conn.Write(masked); err != nil {
			return err
		}
	}
	return nil
}

func applyWebSocketMask(data []byte, mask [wsMaskKeyBytes]byte) {
	for i := range data {
		data[i] ^= mask[i%wsMaskKeyBytes]
	}
}

func parseClosePayload(payload []byte) (uint16, string) {
	if len(payload) < wsCloseCodeBytes {
		return discordCloseNormal, ""
	}
	code := binary.BigEndian.Uint16(payload[:wsCloseCodeBytes])
	reason := string(payload[wsCloseCodeBytes:])
	return code, reason
}
