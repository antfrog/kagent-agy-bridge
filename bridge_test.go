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
	"testing"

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
	replies := strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"session not found"}}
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
