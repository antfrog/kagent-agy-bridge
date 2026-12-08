package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var errLoginRequired = errors.New("Antigravity Google login required")

type acpError struct {
	method  string
	code    int
	message string
}

func (e acpError) Error() string {
	return fmt.Sprintf("ACP %s failed (%d)", e.method, e.code)
}

func shouldTrySessionLoad(err error) bool {
	var rpcErr acpError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return strings.Contains(strings.ToLower(rpcErr.message), "session/load")
}

func isSessionMissing(err error) bool {
	var rpcErr acpError
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.code == -32002 {
		return true
	}
	if rpcErr.code == -32603 {
		return false
	}
	msg := strings.ToLower(rpcErr.message)
	for _, phrase := range []string{"not found", "expired", "no such session", "unknown session", "invalid session"} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}

type acpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type acpClient struct {
	input  *json.Encoder
	output *bufio.Scanner
	nextID int
}

func (c *acpClient) call(method string, params, result any, onUpdate func(json.RawMessage)) error {
	c.nextID++
	id := json.RawMessage(fmt.Sprint(c.nextID))
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if err := c.input.Encode(acpMessage{JSONRPC: "2.0", ID: id, Method: method, Params: data}); err != nil {
		return err
	}
	for c.output.Scan() {
		var message acpMessage
		if err := json.Unmarshal(c.output.Bytes(), &message); err != nil {
			return err
		}
		if message.Method != "" {
			switch {
			case message.Method == "session/update" && onUpdate != nil:
				onUpdate(message.Params)
			case message.Method == "session/request_permission" && len(message.ID) != 0:
				reply := acpMessage{JSONRPC: "2.0", ID: message.ID, Result: json.RawMessage(`{"outcome":{"outcome":"cancelled"}}`)}
				if err := c.input.Encode(reply); err != nil {
					return err
				}
			case len(message.ID) != 0:
				reply := map[string]any{"jsonrpc": "2.0", "id": message.ID, "error": map[string]any{"code": -32601, "message": "unsupported client method"}}
				if err := c.input.Encode(reply); err != nil {
					return err
				}
			}
			continue
		}
		if string(message.ID) != string(id) {
			continue
		}
		if message.Error != nil {
			if message.Error.Code == -32000 && strings.Contains(strings.ToLower(message.Error.Message), "authentication required") {
				return errLoginRequired
			}
			return acpError{method: method, code: message.Error.Code, message: message.Error.Message}
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(message.Result, result)
	}
	if err := c.output.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func runTurn(ctx context.Context, request turn) (answer, error) {
	dir := filepath.Join("/tmp/agy-workspaces", contextHash(request.ContextID))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return answer{}, err
	}
	command := exec.CommandContext(ctx, "/opt/agy/agy", "acp")
	command.Dir = dir
	command.Env = []string{"HOME=/home/agy", "PATH=/opt/agy:/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8"}
	command.Stderr = io.Discard
	stdin, err := command.StdinPipe()
	if err != nil {
		return answer{}, err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return answer{}, err
	}
	if err := command.Start(); err != nil {
		return answer{}, err
	}
	defer func() {
		_ = stdin.Close()
		_ = command.Process.Kill()
		_ = command.Wait()
	}()

	client := acpClient{input: json.NewEncoder(stdin), output: bufio.NewScanner(stdout)}
	client.output.Buffer(make([]byte, 4096), maxReplyBytes)
	return promptACP(&client, dir, request)
}

func promptACP(client *acpClient, dir string, request turn) (answer, error) {
	var initialization struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	if err := client.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, &initialization, nil); err != nil {
		return answer{}, err
	}
	if initialization.ProtocolVersion != 1 {
		return answer{}, errors.New("unsupported ACP protocol version")
	}

	sessionID := request.SessionID
	if sessionID != "" {
		resumeParams := map[string]any{"cwd": dir, "mcpServers": []any{}, "sessionId": sessionID}
		if err := client.call("session/resume", resumeParams, nil, nil); err != nil {
			if shouldTrySessionLoad(err) {
				err = client.call("session/load", resumeParams, nil, nil)
			}
			if err != nil {
				if !isSessionMissing(err) {
					return answer{}, err
				}
				sessionID = ""
			}
		}
	}
	if sessionID == "" {
		var session struct {
			SessionID string `json:"sessionId"`
		}
		newParams := map[string]any{"cwd": dir, "mcpServers": []any{}}
		if err := client.call("session/new", newParams, &session, nil); err != nil {
			return answer{}, err
		}
		sessionID = session.SessionID
	}
	if sessionID == "" {
		return answer{}, errors.New("ACP returned an empty session ID")
	}
	if err := client.call("session/set_mode", map[string]string{"sessionId": sessionID, "modeId": "plan"}, nil, nil); err != nil {
		return answer{}, err
	}

	var reply strings.Builder
	var replyTooLarge bool
	var stopped struct {
		Reason string `json:"stopReason"`
	}
	promptParams := map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]string{{"type": "text", "text": request.Prompt}},
	}
	err := client.call("session/prompt", promptParams, &stopped, func(raw json.RawMessage) {
		var event struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				Kind    string `json:"sessionUpdate"`
				Content struct {
					Text string `json:"text"`
					Type string `json:"type"`
				} `json:"content"`
			} `json:"update"`
		}
		if json.Unmarshal(raw, &event) != nil || event.SessionID != sessionID ||
			event.Update.Kind != "agent_message_chunk" || event.Update.Content.Type != "text" {
			return
		}
		if reply.Len()+len(event.Update.Content.Text) > maxReplyBytes {
			replyTooLarge = true
			return
		}
		reply.WriteString(event.Update.Content.Text)
	})
	if err != nil {
		return answer{}, err
	}
	if replyTooLarge {
		return answer{}, errors.New("Antigravity reply exceeded the size limit")
	}
	if stopped.Reason != "end_turn" || reply.Len() == 0 {
		return answer{}, errors.New("Antigravity did not complete the turn")
	}
	return answer{SessionID: sessionID, Text: reply.String()}, nil
}

func runnerHandler(token string, invoke func(context.Context, turn) (answer, error)) http.Handler {
	inFlight := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/turn", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var input turn
		body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*maxPromptBytes+2048))
		body.DisallowUnknownFields()
		if err := body.Decode(&input); err != nil || body.Decode(new(any)) != io.EOF ||
			input.ContextID == "" || len(input.ContextID) > 128 || len(input.SessionID) > 128 ||
			strings.TrimSpace(input.Prompt) == "" || len(input.Prompt) > maxPromptBytes {
			http.Error(w, "invalid turn", http.StatusBadRequest)
			return
		}
		select {
		case inFlight <- struct{}{}:
			defer func() { <-inFlight }()
		default:
			http.Error(w, "Antigravity is busy", http.StatusTooManyRequests)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), turnTimeout)
		defer cancel()
		response, err := invoke(ctx, input)
		switch {
		case errors.Is(err, errLoginRequired):
			http.Error(w, "Antigravity Google login required", http.StatusPreconditionRequired)
		case ctx.Err() != nil:
			http.Error(w, "Antigravity turn timed out", http.StatusGatewayTimeout)
		case err != nil:
			http.Error(w, "Antigravity request failed", http.StatusBadGateway)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(response)
		}
	})
	return mux
}

func serveRunner() error {
	token := os.Getenv("AGY_BRIDGE_TOKEN")
	if len(token) < 32 {
		return errors.New("AGY_BRIDGE_TOKEN must contain at least 32 bytes")
	}
	server := http.Server{
		Addr:              ":8080",
		Handler:           runnerHandler(token, runTurn),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      turnTimeout + 5*time.Second,
		IdleTimeout:       30 * time.Second,
	}
	return server.ListenAndServe()
}
