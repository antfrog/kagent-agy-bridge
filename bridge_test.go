package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
