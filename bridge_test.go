package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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

	t.Run("only prepended on first turn per context", func(t *testing.T) {
		var seen []turn
		failNext := true
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var input turn
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			seen = append(seen, input)
			if failNext {
				failNext = false
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			sessionID := input.SessionID
			if sessionID == "" {
				sessionID = "sess-" + input.ContextID
			}
			_ = json.NewEncoder(w).Encode(answer{SessionID: sessionID, Text: "ok"})
		}))
		defer server.Close()

		executor := &actorExecutor{
			endpoint:     server.URL,
			client:       server.Client(),
			stateDir:     t.TempDir(),
			instructions: "Diagnose the outage.",
		}
		send := func(contextID, msg string) error {
			req := &a2asrv.ExecutorContext{
				ContextID: contextID,
				Message:   a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(msg)),
			}
			_, err := executor.prompt(context.Background(), req)
			return err
		}

		// Failed first turn does not store a session, so retry still prepends instructions.
		if err := send("ctx-a", "first"); err == nil {
			t.Fatal("expected first attempt to fail")
		}
		if err := send("ctx-a", "first retry"); err != nil {
			t.Fatalf("retry error = %v", err)
		}
		// Resumed turns omit instructions and get the full 16 KiB budget.
		if err := send("ctx-a", "second"); err != nil {
			t.Fatalf("second turn error = %v", err)
		}
		fullBudget := strings.Repeat("y", maxPromptBytes)
		if err := send("ctx-a", fullBudget); err != nil {
			t.Fatalf("full-budget resumed turn error = %v", err)
		}
		// A separate context still gets instructions on its own first turn.
		if err := send("ctx-b", "hello b"); err != nil {
			t.Fatalf("ctx-b first turn error = %v", err)
		}

		want := []string{
			"Agent instructions:\nDiagnose the outage.\n\nUser message:\nfirst",
			"Agent instructions:\nDiagnose the outage.\n\nUser message:\nfirst retry",
			"second",
			fullBudget,
			"Agent instructions:\nDiagnose the outage.\n\nUser message:\nhello b",
		}
		if len(seen) != len(want) {
			t.Fatalf("got %d turns, want %d", len(seen), len(want))
		}
		for i, w := range want {
			if seen[i].Prompt != w {
				t.Fatalf("turn %d prompt mismatch: got %d bytes, want %d bytes", i, len(seen[i].Prompt), len(w))
			}
		}
	})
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

func TestTailBuffer(t *testing.T) {
	t.Run("exact fit is not truncated", func(t *testing.T) {
		buf := newTailBuffer(8)
		_, _ = buf.Write([]byte("1234"))
		_, _ = buf.Write([]byte("5678"))
		got, truncated := buf.Snapshot()
		if got != "12345678" || truncated {
			t.Fatalf("Snapshot() = (%q, %v), want (\"12345678\", false)", got, truncated)
		}
	})

	t.Run("wraps and keeps tail", func(t *testing.T) {
		buf := newTailBuffer(8)
		for _, chunk := range []string{"12345", "67890", "abc"} {
			n, err := buf.Write([]byte(chunk))
			if err != nil || n != len(chunk) {
				t.Fatalf("Write(%q) = (%d, %v)", chunk, n, err)
			}
		}
		got, truncated := buf.Snapshot()
		if got != "67890abc" || !truncated {
			t.Fatalf("Snapshot() = (%q, %v), want (\"67890abc\", true)", got, truncated)
		}
	})

	t.Run("single write larger than limit", func(t *testing.T) {
		buf := newTailBuffer(8)
		n, err := buf.Write([]byte("abcdefghijkl"))
		if err != nil || n != 12 {
			t.Fatalf("Write() = (%d, %v)", n, err)
		}
		got, truncated := buf.Snapshot()
		if got != "efghijkl" || !truncated {
			t.Fatalf("Snapshot() = (%q, %v), want (\"efghijkl\", true)", got, truncated)
		}
	})

	t.Run("trims partial leading utf8 rune on truncation", func(t *testing.T) {
		buf := newTailBuffer(7)
		_, _ = buf.Write([]byte("가나다라"))
		got, truncated := buf.Snapshot()
		if !truncated || !utf8.ValidString(got) || got != "다라" {
			t.Fatalf("Snapshot() = (%q, %v), want valid UTF-8 \"다라\" and truncated=true", got, truncated)
		}
	})
}

func TestHelperACPProcess(t *testing.T) {
	mode := os.Getenv("AGY_TEST_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "crash":
		_, _ = fmt.Fprintln(os.Stderr, "fatal: credential store unavailable")
		os.Exit(1)
	case "noisy-crash":
		_, _ = fmt.Fprint(os.Stderr, "OLD_MARKER\n")
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("x", maxStderrBytes*2))
		_, _ = fmt.Fprint(os.Stderr, "\nTAIL_MARKER\n")
		os.Exit(1)
	case "success-with-stderr":
		_, _ = fmt.Fprintln(os.Stderr, "debug: noisy startup warning")
		scanner := bufio.NewScanner(os.Stdin)
		enc := json.NewEncoder(os.Stdout)
		for scanner.Scan() {
			var msg acpMessage
			if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
				os.Exit(2)
			}
			switch msg.Method {
			case "initialize":
				_ = enc.Encode(acpMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"protocolVersion":1}`)})
			case "session/new":
				_ = enc.Encode(acpMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"sessionId":"s1"}`)})
			case "session/set_mode":
				_ = enc.Encode(acpMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{}`)})
			case "session/prompt":
				_ = enc.Encode(acpMessage{
					JSONRPC: "2.0",
					Method:  "session/update",
					Params:  json.RawMessage(`{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}}`),
				})
				_ = enc.Encode(acpMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"stopReason":"end_turn"}`)})
				os.Exit(0)
			}
		}
		os.Exit(0)
	}
}

func TestRunCommandTurnStderrLogging(t *testing.T) {
	helperSpec := func(t *testing.T, mode string, logs *[]string) acpCommandSpec {
		t.Helper()
		return acpCommandSpec{
			workspaceRoot: t.TempDir(),
			bin:           os.Args[0],
			args:          []string{"-test.run=^TestHelperACPProcess$"},
			env:           append(os.Environ(), "AGY_TEST_HELPER_MODE="+mode),
			logf: func(format string, args ...any) {
				*logs = append(*logs, fmt.Sprintf(format, args...))
			},
		}
	}

	t.Run("logs stderr on failure", func(t *testing.T) {
		var logs []string
		_, err := runCommandTurn(context.Background(), turn{ContextID: "ctx-1", Prompt: "hi"}, helperSpec(t, "crash", &logs))
		if err == nil {
			t.Fatal("expected error from crashing helper")
		}
		if len(logs) != 1 || !strings.Contains(logs[0], "fatal: credential store unavailable") {
			t.Fatalf("unexpected logs: %v", logs)
		}
		if strings.Contains(logs[0], "stderr (truncated):") {
			t.Fatalf("small stderr should not be marked truncated: %s", logs[0])
		}
	})

	t.Run("truncates large stderr to tail", func(t *testing.T) {
		var logs []string
		_, err := runCommandTurn(context.Background(), turn{ContextID: "ctx-2", Prompt: "hi"}, helperSpec(t, "noisy-crash", &logs))
		if err == nil {
			t.Fatal("expected error from noisy crashing helper")
		}
		if len(logs) != 1 {
			t.Fatalf("expected 1 log entry, got %d: %v", len(logs), logs)
		}
		if !strings.Contains(logs[0], "stderr (truncated):") || !strings.Contains(logs[0], "TAIL_MARKER") {
			t.Fatalf("expected truncated tail in log, got len=%d", len(logs[0]))
		}
		if strings.Contains(logs[0], "OLD_MARKER") {
			t.Fatal("expected old stderr bytes to be dropped")
		}
		if len(logs[0]) > maxStderrBytes+512 {
			t.Fatalf("log line too large: %d bytes", len(logs[0]))
		}
	})

	t.Run("does not log stderr on success", func(t *testing.T) {
		var logs []string
		got, err := runCommandTurn(context.Background(), turn{ContextID: "ctx-3", Prompt: "hi"}, helperSpec(t, "success-with-stderr", &logs))
		if err != nil || got != (answer{SessionID: "s1", Text: "hello"}) {
			t.Fatalf("runCommandTurn() = (%v, %v)", got, err)
		}
		if len(logs) != 0 {
			t.Fatalf("expected no logs on success, got %v", logs)
		}
	})

	t.Run("http response hides stderr while runner logs it", func(t *testing.T) {
		var logs []string
		spec := helperSpec(t, "crash", &logs)
		handler := runnerHandler("secret-token", func(ctx context.Context, input turn) (answer, error) {
			return runCommandTurn(ctx, input, spec)
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/turn", strings.NewReader(`{"contextId":"ctx-4","prompt":"hi"}`))
		req.Header.Set("Authorization", "Bearer secret-token")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)

		if recorder.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadGateway)
		}
		if strings.Contains(recorder.Body.String(), "credential store unavailable") {
			t.Fatalf("stderr leaked in HTTP response: %q", recorder.Body.String())
		}
		if len(logs) != 1 || !strings.Contains(logs[0], "fatal: credential store unavailable") {
			t.Fatalf("expected stderr in runner logs, got %v", logs)
		}
	})
}
