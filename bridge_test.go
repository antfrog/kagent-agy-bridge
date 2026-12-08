package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

func TestResumeACPConversation(t *testing.T) {
	replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"result":{}}
{"jsonrpc":"2.0","id":3,"result":{}}
{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"other","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ignore"}}}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"conversation","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"remembered"}}}}
{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn"}}
`)
	var writes bytes.Buffer
	client := acpClient{input: json.NewEncoder(&writes), output: bufio.NewScanner(replies)}
	reply, err := promptACP(&client, "/tmp/workspace", turn{SessionID: "conversation", Prompt: "repeat"})
	if err != nil || reply != (answer{SessionID: "conversation", Text: "remembered"}) {
		t.Fatalf("unexpected reply: %v, %v", reply, err)
	}
	calls := bufio.NewScanner(&writes)
	for _, method := range []string{"initialize", "session/resume", "session/set_mode", "session/prompt"} {
		var message acpMessage
		if !calls.Scan() || json.Unmarshal(calls.Bytes(), &message) != nil || message.Method != method {
			t.Fatalf("expected ACP method %s", method)
		}
	}
	var denied acpMessage
	if !calls.Scan() || json.Unmarshal(calls.Bytes(), &denied) != nil ||
		string(denied.ID) != `"permission"` || !bytes.Contains(denied.Result, []byte(`"cancelled"`)) {
		t.Fatal("ACP permission request was not declined")
	}
}

func TestResumeFailureFallsBackToNewSession(t *testing.T) {
	for _, tc := range []struct {
		name  string
		error string
	}{
		{name: "resource not found", error: `{"code":-32002,"message":"Session not found: expired"}`},
		{name: "session expired", error: `{"code":-32000,"message":"session expired"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"error":` + tc.error + `}
{"jsonrpc":"2.0","id":3,"result":{"sessionId":"fresh"}}
{"jsonrpc":"2.0","id":4,"result":{}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fresh","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"recovered"}}}}
{"jsonrpc":"2.0","id":5,"result":{"stopReason":"end_turn"}}
`)
			var writes bytes.Buffer
			client := acpClient{input: json.NewEncoder(&writes), output: bufio.NewScanner(replies)}
			reply, err := promptACP(&client, "/tmp/workspace", turn{SessionID: "expired", Prompt: "hello"})
			if err != nil || reply != (answer{SessionID: "fresh", Text: "recovered"}) {
				t.Fatalf("unexpected reply: %v, %v", reply, err)
			}
			calls := bufio.NewScanner(&writes)
			for _, method := range []string{"initialize", "session/resume", "session/new", "session/set_mode", "session/prompt"} {
				var message acpMessage
				if !calls.Scan() || json.Unmarshal(calls.Bytes(), &message) != nil || message.Method != method {
					t.Fatalf("expected ACP method %s", method)
				}
				if method == "session/new" && bytes.Contains(message.Params, []byte("sessionId")) {
					t.Fatalf("session/new should not include sessionId: %s", message.Params)
				}
				if (method == "session/set_mode" || method == "session/prompt") && !bytes.Contains(message.Params, []byte(`"sessionId":"fresh"`)) {
					t.Fatalf("%s did not use new session ID: %s", method, message.Params)
				}
			}
		})
	}
}

func TestResumeInternalErrorDoesNotFallback(t *testing.T) {
	replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"error":{"code":-32603,"message":"internal error"}}
`)
	var writes bytes.Buffer
	client := acpClient{input: json.NewEncoder(&writes), output: bufio.NewScanner(replies)}
	_, err := promptACP(&client, "/tmp/workspace", turn{SessionID: "existing", Prompt: "hello"})
	if err == nil {
		t.Fatal("expected error on internal resume failure")
	}
	calls := bufio.NewScanner(&writes)
	for _, method := range []string{"initialize", "session/resume"} {
		var message acpMessage
		if !calls.Scan() || json.Unmarshal(calls.Bytes(), &message) != nil || message.Method != method {
			t.Fatalf("expected ACP method %s", method)
		}
	}
	if calls.Scan() {
		t.Fatalf("unexpected extra ACP call: %s", calls.Text())
	}
}

func TestResumeReadFailureUsesSessionLoad(t *testing.T) {
	t.Run("not found falls back to new", func(t *testing.T) {
		replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"error":{"code":-32603,"message":"Failed to read session expired; retry, or load it with session/load"}}
{"jsonrpc":"2.0","id":3,"error":{"code":-32002,"message":"Session not found: expired"}}
{"jsonrpc":"2.0","id":4,"result":{"sessionId":"fresh"}}
{"jsonrpc":"2.0","id":5,"result":{}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fresh","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"recovered"}}}}
{"jsonrpc":"2.0","id":6,"result":{"stopReason":"end_turn"}}
`)
		var writes bytes.Buffer
		client := acpClient{input: json.NewEncoder(&writes), output: bufio.NewScanner(replies)}
		reply, err := promptACP(&client, "/tmp/workspace", turn{SessionID: "expired", Prompt: "hello"})
		if err != nil || reply != (answer{SessionID: "fresh", Text: "recovered"}) {
			t.Fatalf("unexpected reply: %v, %v", reply, err)
		}
		calls := bufio.NewScanner(&writes)
		for _, method := range []string{"initialize", "session/resume", "session/load", "session/new", "session/set_mode", "session/prompt"} {
			var message acpMessage
			if !calls.Scan() || json.Unmarshal(calls.Bytes(), &message) != nil || message.Method != method {
				t.Fatalf("expected ACP method %s", method)
			}
		}
	})

	t.Run("loaded preserves existing session", func(t *testing.T) {
		replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"error":{"code":-32603,"message":"Failed to read session existing; retry, or load it with session/load"}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"existing","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"history"}}}}
{"jsonrpc":"2.0","id":3,"result":{}}
{"jsonrpc":"2.0","id":4,"result":{}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"existing","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"continued"}}}}
{"jsonrpc":"2.0","id":5,"result":{"stopReason":"end_turn"}}
`)
		var writes bytes.Buffer
		client := acpClient{input: json.NewEncoder(&writes), output: bufio.NewScanner(replies)}
		reply, err := promptACP(&client, "/tmp/workspace", turn{SessionID: "existing", Prompt: "hello"})
		if err != nil || reply != (answer{SessionID: "existing", Text: "continued"}) {
			t.Fatalf("unexpected reply: %v, %v", reply, err)
		}
		calls := bufio.NewScanner(&writes)
		for _, method := range []string{"initialize", "session/resume", "session/load", "session/set_mode", "session/prompt"} {
			var message acpMessage
			if !calls.Scan() || json.Unmarshal(calls.Bytes(), &message) != nil || message.Method != method {
				t.Fatalf("expected ACP method %s", method)
			}
		}
	})

	t.Run("load internal error does not fallback", func(t *testing.T) {
		replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"error":{"code":-32603,"message":"Failed to read session existing; retry, or load it with session/load"}}
{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"internal error"}}
`)
		var writes bytes.Buffer
		client := acpClient{input: json.NewEncoder(&writes), output: bufio.NewScanner(replies)}
		_, err := promptACP(&client, "/tmp/workspace", turn{SessionID: "existing", Prompt: "hello"})
		if err == nil {
			t.Fatal("expected error when session/load fails internally")
		}
		calls := bufio.NewScanner(&writes)
		for _, method := range []string{"initialize", "session/resume", "session/load"} {
			var message acpMessage
			if !calls.Scan() || json.Unmarshal(calls.Bytes(), &message) != nil || message.Method != method {
				t.Fatalf("expected ACP method %s", method)
			}
		}
		if calls.Scan() {
			t.Fatalf("unexpected extra ACP call: %s", calls.Text())
		}
	})
}

func TestResumeLoginRequiredDoesNotFallback(t *testing.T) {
	replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"Authentication required"}}
`)
	var writes bytes.Buffer
	client := acpClient{input: json.NewEncoder(&writes), output: bufio.NewScanner(replies)}
	_, err := promptACP(&client, "/tmp/workspace", turn{SessionID: "expired", Prompt: "hello"})
	if !errors.Is(err, errLoginRequired) {
		t.Fatalf("expected errLoginRequired, got %v", err)
	}
	calls := bufio.NewScanner(&writes)
	for _, method := range []string{"initialize", "session/resume"} {
		var message acpMessage
		if !calls.Scan() || json.Unmarshal(calls.Bytes(), &message) != nil || message.Method != method {
			t.Fatalf("expected ACP method %s", method)
		}
	}
	if calls.Scan() {
		t.Fatalf("unexpected extra ACP call: %s", calls.Text())
	}
}

func TestRunnerRequiresGatewayCredential(t *testing.T) {
	calls := 0
	handler := runnerHandler("expected", func(_ context.Context, input turn) (answer, error) {
		calls++
		return answer{SessionID: input.SessionID, Text: input.Prompt}, nil
	})
	for _, request := range []struct {
		token  string
		status int
	}{{"placeholder", http.StatusForbidden}, {"expected", http.StatusOK}} {
		req := httptest.NewRequest(http.MethodPost, "/v1/turn",
			strings.NewReader(`{"contextId":"test","sessionId":"session","prompt":"hello"}`))
		req.Header.Set("Authorization", "Bearer "+request.token)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != request.status {
			t.Fatalf("status %d, expected %d", recorder.Code, request.status)
		}
	}
	if calls != 1 {
		t.Fatalf("forwarded %d requests, expected one", calls)
	}
}

func TestActorForwardsTemplateInstructions(t *testing.T) {
	for _, tc := range []struct {
		name         string
		instructions string
		message      string
		want         string
	}{
		{name: "plain", message: "an event", want: "an event"},
		{
			name: "configured", instructions: "Diagnose the outage.", message: "an event",
			want: "Agent instructions:\nDiagnose the outage.\n\nUser message:\nan event",
		},
		{name: "blank message", instructions: "Diagnose the outage.", message: " "},
		{name: "combined limit", instructions: "Diagnose the outage.", message: strings.Repeat("x", maxPromptBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input turn
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if tc.want == "" || input.Prompt != tc.want {
					t.Errorf("unexpected forwarded prompt (%d bytes)", len(input.Prompt))
				}
				_ = json.NewEncoder(w).Encode(answer{SessionID: "session", Text: "response"})
			}))
			defer server.Close()

			executor := actorExecutor{
				endpoint: server.URL, client: server.Client(), stateDir: t.TempDir(), instructions: tc.instructions,
			}
			request := &a2asrv.ExecutorContext{
				ContextID: "context", Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(tc.message)),
			}
			got, err := executor.prompt(context.Background(), request)
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected invalid message to be rejected")
				}
				return
			}
			if err != nil || got != "response" {
				t.Fatalf("answer = %q, error = %v", got, err)
			}
		})
	}
}

func TestActorIsolatesSessionsPerContext(t *testing.T) {
	var seen []turn
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input turn
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		seen = append(seen, input)
		sessionID := input.SessionID
		if sessionID == "" {
			sessionID = "sess-" + input.ContextID
		}
		_ = json.NewEncoder(w).Encode(answer{SessionID: sessionID, Text: "ok-" + sessionID})
	}))
	defer server.Close()

	stateDir := t.TempDir()
	executor := actorExecutor{endpoint: server.URL, client: server.Client(), stateDir: stateDir}

	call := func(contextID, msg string) string {
		t.Helper()
		req := &a2asrv.ExecutorContext{
			ContextID: contextID,
			Message:   a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(msg)),
		}
		got, err := executor.prompt(context.Background(), req)
		if err != nil {
			t.Fatalf("prompt(%q) error = %v", contextID, err)
		}
		return got
	}

	call("ctx-a", "first a")
	call("ctx-b", "first b")
	call("ctx-a", "second a")
	call("ctx-b", "second b")

	wantSessions := []string{"", "", "sess-ctx-a", "sess-ctx-b"}
	if len(seen) != len(wantSessions) {
		t.Fatalf("got %d turns, want %d", len(seen), len(wantSessions))
	}
	for i, want := range wantSessions {
		if seen[i].SessionID != want {
			t.Fatalf("turn %d (context %q): SessionID = %q, want %q", i, seen[i].ContextID, seen[i].SessionID, want)
		}
	}
	for _, ctxID := range []string{"ctx-a", "ctx-b"} {
		data, err := os.ReadFile(filepath.Join(stateDir, "sessions", contextHash(ctxID)))
		if err != nil || string(data) != "sess-"+ctxID {
			t.Fatalf("stored session for %q = %q, err = %v", ctxID, string(data), err)
		}
	}
}

func TestActorOverwritesReplacedSessionID(t *testing.T) {
	var seen []string
	replies := []string{"session-1", "session-2", "session-2"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input turn
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		idx := len(seen)
		seen = append(seen, input.SessionID)
		_ = json.NewEncoder(w).Encode(answer{SessionID: replies[idx], Text: "ok"})
	}))
	defer server.Close()

	stateDir := t.TempDir()
	executor := actorExecutor{endpoint: server.URL, client: server.Client(), stateDir: stateDir}
	req := &a2asrv.ExecutorContext{
		ContextID: "ctx-1",
		Message:   a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("hello")),
	}
	for range 3 {
		if _, err := executor.prompt(context.Background(), req); err != nil {
			t.Fatalf("prompt error = %v", err)
		}
	}

	want := []string{"", "session-1", "session-2"}
	for i, w := range want {
		if seen[i] != w {
			t.Fatalf("turn %d: sent SessionID = %q, want %q", i, seen[i], w)
		}
	}
	stored, err := os.ReadFile(filepath.Join(stateDir, "sessions", contextHash("ctx-1")))
	if err != nil || string(stored) != "session-2" {
		t.Fatalf("stored session = %q, err = %v", string(stored), err)
	}
}

func TestActorSerializesTurnsPerContext(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	turn1Entered := make(chan struct{})
	releaseTurn1 := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input turn
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		callIndex := len(seen)
		seen = append(seen, input.SessionID)
		mu.Unlock()

		sessionID := input.SessionID
		if sessionID == "" {
			sessionID = "session-1"
		}
		if callIndex == 0 {
			close(turn1Entered)
			<-releaseTurn1
		}
		_ = json.NewEncoder(w).Encode(answer{SessionID: sessionID, Text: "ok"})
	}))
	defer server.Close()

	stateDir := t.TempDir()
	executor := &actorExecutor{endpoint: server.URL, client: server.Client(), stateDir: stateDir}
	newReq := func(msg string) *a2asrv.ExecutorContext {
		return &a2asrv.ExecutorContext{
			ContextID: "ctx-1",
			Message:   a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(msg)),
		}
	}

	errCh := make(chan error, 2)
	go func() {
		_, err := executor.prompt(context.Background(), newReq("turn 1"))
		errCh <- err
	}()
	<-turn1Entered

	go func() {
		_, err := executor.prompt(context.Background(), newReq("turn 2"))
		errCh <- err
	}()

	key := contextHash("ctx-1")
	deadline := time.Now().Add(2 * time.Second)
	for {
		executor.locks.mu.Lock()
		entry := executor.locks.locks[key]
		refs := 0
		if entry != nil {
			refs = entry.refs
		}
		executor.locks.mu.Unlock()
		if refs == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for second turn to queue on context lock")
		}
		time.Sleep(time.Millisecond)
	}

	// Verify canceled context does not hang behind the held lock.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executor.prompt(canceledCtx, newReq("canceled")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	mu.Lock()
	if len(seen) != 1 {
		mu.Unlock()
		t.Fatalf("expected only first turn to reach runner while in flight, got %d", len(seen))
	}
	mu.Unlock()

	close(releaseTurn1)
	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatalf("prompt error = %v", err)
		}
	}

	if _, err := executor.prompt(context.Background(), newReq("turn 3")); err != nil {
		t.Fatalf("turn 3 error = %v", err)
	}

	want := []string{"", "session-1", "session-1"}
	if len(seen) != len(want) {
		t.Fatalf("got %d turns, want %d", len(seen), len(want))
	}
	for i, w := range want {
		if seen[i] != w {
			t.Fatalf("turn %d: sent SessionID = %q, want %q", i, seen[i], w)
		}
	}

	executor.locks.mu.Lock()
	remaining := len(executor.locks.locks)
	executor.locks.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected all context locks cleaned up, %d remaining", remaining)
	}
}

func TestRunnerEndpointNormalization(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "", wantErr: true},
		{raw: "   ", wantErr: true},
		{raw: "/", wantErr: true},
		{raw: "///", wantErr: true},
		{raw: " / ", wantErr: true},
		{raw: "http://agy-runner:8080", want: "http://agy-runner:8080"},
		{raw: "http://agy-runner:8080/", want: "http://agy-runner:8080"},
		{raw: "http://agy-runner:8080///", want: "http://agy-runner:8080"},
		{raw: " http://agy-runner:8080/ ", want: "http://agy-runner:8080"},
	} {
		got, err := runnerEndpoint(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("runnerEndpoint(%q) = %q, expected error", tc.raw, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("runnerEndpoint(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
	}
}

func TestServeActorRejectsSlashOnlyRunnerURL(t *testing.T) {
	t.Setenv("AGY_RUNNER_URL", "///")
	if err := serveActor(); err == nil || err.Error() != "AGY_RUNNER_URL is required" {
		t.Fatalf("serveActor() error = %v, want AGY_RUNNER_URL is required", err)
	}
}

func TestActorTrimsTrailingSlashInRequestPath(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(answer{SessionID: "session-1", Text: "ok"})
	}))
	defer server.Close()

	executor := &actorExecutor{
		endpoint: server.URL + "///",
		client:   server.Client(),
		stateDir: t.TempDir(),
	}
	req := &a2asrv.ExecutorContext{
		ContextID: "ctx-1",
		Message:   a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("hello")),
	}
	got, err := executor.prompt(context.Background(), req)
	if err != nil || got != "ok" {
		t.Fatalf("prompt() = (%q, %v), want (\"ok\", nil)", got, err)
	}
	if gotPath != "/v1/turn" {
		t.Fatalf("request path = %q, want /v1/turn", gotPath)
	}
}
