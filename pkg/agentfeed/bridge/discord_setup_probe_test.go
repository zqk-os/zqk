package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateDiscordBotToken(t *testing.T) {
	t.Parallel()

	const secretTok = "mfa-secret-bot-token-value-123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/@me" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bot "+secretTok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401: Unauthorized for token ` + secretTok + `"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"bot-user-42","username":"zqk-bot","bot":true}`))
	}))
	defer srv.Close()

	user, err := ValidateDiscordBotToken(context.Background(), srv.URL, secretTok, srv.Client())
	if err != nil {
		t.Fatalf("ValidateDiscordBotToken valid: %v", err)
	}
	if user.ID != "bot-user-42" || user.Username != "zqk-bot" || !user.Bot {
		t.Fatalf("unexpected bot user: %+v", user)
	}

	// Unauthorized response must fail closed and redact the token.
	_, err = ValidateDiscordBotToken(context.Background(), srv.URL, "wrong-token", srv.Client())
	if err == nil {
		t.Fatal("expected error for wrong token")
	}

	// If server echoes token in error body, ValidateDiscordBotToken must redact it.
	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("rejected " + secretTok))
	}))
	defer echoSrv.Close()

	_, err = ValidateDiscordBotToken(context.Background(), echoSrv.URL, secretTok, echoSrv.Client())
	if err == nil {
		t.Fatal("expected error for 401")
	}
	if strings.Contains(err.Error(), secretTok) {
		t.Fatalf("bot token leaked in error: %v", err)
	}

	// Invalid base URL fails closed.
	if _, err := ValidateDiscordBotToken(context.Background(), "ftp://bad.example.com", secretTok, nil); err == nil {
		t.Fatal("expected error for non-http scheme")
	}
}

func TestProbeDiscordGateway_ReadyAndFatalClose(t *testing.T) {
	t.Parallel()

	const botToken = "gateway-probe-secret-token-xyz"

	readyGW := newMockDiscordGateway(t, func(ws *mockWSConn, _ int) {
		_ = ws.writeJSON(gatewayPayload{
			Op: discordGatewayOpHello,
			D:  json.RawMessage(`{"heartbeat_interval":41250}`),
		})
		identify, err := ws.readPayload()
		if err != nil || identify.Op != discordGatewayOpIdentify {
			return
		}
		_ = ws.writeJSON(gatewayPayload{
			Op: discordGatewayOpDispatch,
			T:  discordEventReady,
			D:  json.RawMessage(`{"session_id":"ses-probe-1","user":{"id":"bot-999","username":"zqk-bot"}}`),
		})
		_, _, _ = ws.readFrame()
	})

	res, err := ProbeDiscordGateway(context.Background(), botToken, readyGW.url, DefaultDiscordGatewayIntents)
	if err != nil {
		t.Fatalf("ProbeDiscordGateway ready: %v", err)
	}
	if !res.Reachable || res.SelfBotUserID != "bot-999" || res.SessionID != "ses-probe-1" {
		t.Fatalf("unexpected probe result: %+v", res)
	}

	// Disallowed intents (4014) must fail closed and never leak botToken.
	disallowedGW := newMockDiscordGateway(t, func(ws *mockWSConn, _ int) {
		_ = ws.writeJSON(gatewayPayload{
			Op: discordGatewayOpHello,
			D:  json.RawMessage(`{"heartbeat_interval":41250}`),
		})
		_, _ = ws.readPayload()
		_ = ws.writeClose(discordCloseDisallowedIntents, "disallowed intents "+botToken)
	})

	_, err = ProbeDiscordGateway(context.Background(), botToken, disallowedGW.url, DefaultDiscordGatewayIntents)
	if err == nil {
		t.Fatal("expected error for 4014 close")
	}
	if strings.Contains(err.Error(), botToken) {
		t.Fatalf("bot token leaked in gateway probe error: %v", err)
	}
}
