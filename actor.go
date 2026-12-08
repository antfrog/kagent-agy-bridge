// The kagent BYO A2A setup is adapted from the Apache-2.0 licensed kagent example.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/kagent-dev/kagent/go/adk/pkg/app"
	"github.com/kagent-dev/kagent/go/adk/pkg/config"
	"github.com/kagent-dev/kagent/go/pkg/logging"
)

type contextLock struct {
	sem  chan struct{}
	refs int
}

type contextLocker struct {
	mu    sync.Mutex
	locks map[string]*contextLock
}

func (l *contextLocker) lock(ctx context.Context, key string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.locks == nil {
		l.locks = make(map[string]*contextLock)
	}
	entry := l.locks[key]
	if entry == nil {
		entry = &contextLock{sem: make(chan struct{}, 1)}
		l.locks[key] = entry
	}
	entry.refs++
	l.mu.Unlock()

	releaseRef := func() {
		l.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(l.locks, key)
		}
		l.mu.Unlock()
	}

	select {
	case entry.sem <- struct{}{}:
		return func() {
			<-entry.sem
			releaseRef()
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}

type actorExecutor struct {
	endpoint     string
	client       *http.Client
	stateDir     string
	instructions string
	locks        contextLocker
}

func (e *actorExecutor) Execute(ctx context.Context, request *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if !yield(a2a.NewSubmittedTask(request, request.Message), nil) {
			return
		}
		text, err := e.prompt(ctx, request)
		state := a2a.TaskStateCompleted
		if err != nil {
			state = a2a.TaskStateFailed
			text = err.Error()
		}
		message := a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(text))
		message.ContextID, message.TaskID = request.ContextID, request.TaskID
		yield(a2a.NewStatusUpdateEvent(request, state, message), nil)
	}
}

func (*actorExecutor) Cancel(_ context.Context, request *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(request, a2a.TaskStateCanceled, nil), nil)
	}
}

func (e *actorExecutor) prompt(ctx context.Context, request *a2asrv.ExecutorContext) (string, error) {
	var parts []string
	for _, part := range request.Message.Parts {
		if _, ok := part.Content.(a2a.Text); !ok {
			return "", errors.New("Antigravity accepts text messages only")
		}
		parts = append(parts, part.Text())
	}
	prompt := strings.Join(parts, "\n")
	if strings.TrimSpace(prompt) == "" || len(prompt) > maxPromptBytes {
		return "", errors.New("Provide a text message of at most 16 KiB")
	}
	contextKey := contextHash(request.ContextID)
	unlock, err := e.locks.lock(ctx, contextKey)
	if err != nil {
		return "", err
	}
	defer unlock()

	sessionsDir := filepath.Join(e.stateDir, "sessions")
	stateFile := filepath.Join(sessionsDir, contextKey)
	previousBytes, err := os.ReadFile(stateFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("Could not read the Antigravity session")
	}
	previous := strings.TrimSpace(string(previousBytes))
	if previous == "" && e.instructions != "" {
		prompt = "Agent instructions:\n" + e.instructions + "\n\nUser message:\n" + prompt
		if len(prompt) > maxPromptBytes {
			return "", errors.New("Agent instructions and message must fit within 16 KiB")
		}
	}

	payload, err := json.Marshal(turn{ContextID: request.ContextID, SessionID: previous, Prompt: prompt})
	if err != nil {
		return "", err
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.endpoint, "/")+"/v1/turn", bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("Invalid Antigravity bridge address")
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	// The Substrate egress gateway replaces this placeholder with the scoped Secret.
	httpRequest.Header.Set("Authorization", "Bearer placeholder")
	resp, err := e.client.Do(httpRequest)
	if err != nil {
		return "", errors.New("Could not reach the Antigravity bridge")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusPreconditionRequired:
		return "", errors.New("Antigravity Google login is required on the agy Pod")
	case http.StatusTooManyRequests:
		return "", errors.New("Antigravity is handling another request. Try again shortly")
	default:
		return "", fmt.Errorf("Antigravity returned HTTP %d", resp.StatusCode)
	}
	var response answer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 6*maxReplyBytes+2048)).Decode(&response); err != nil ||
		response.SessionID == "" || len(response.SessionID) > 128 || len(response.Text) > maxReplyBytes {
		return "", errors.New("Invalid Antigravity reply")
	}
	if response.SessionID != previous {
		if err := os.MkdirAll(sessionsDir, 0700); err != nil {
			return "", errors.New("Could not store the Antigravity session")
		}
		staged, err := os.CreateTemp(sessionsDir, filepath.Base(stateFile)+".tmp-*")
		if err != nil {
			return "", errors.New("Could not store the Antigravity session")
		}
		stagedPath := staged.Name()
		if _, err := staged.WriteString(response.SessionID); err != nil {
			_ = staged.Close()
			_ = os.Remove(stagedPath)
			return "", errors.New("Could not store the Antigravity session")
		}
		if err := staged.Close(); err != nil {
			_ = os.Remove(stagedPath)
			return "", errors.New("Could not store the Antigravity session")
		}
		if err := os.Rename(stagedPath, stateFile); err != nil {
			_ = os.Remove(stagedPath)
			return "", errors.New("Could not store the Antigravity session")
		}
	}
	return response.Text, nil
}

func runnerEndpoint(raw string) (string, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(raw), "/")
	if endpoint == "" {
		return "", errors.New("AGY_RUNNER_URL is required")
	}
	return endpoint, nil
}

func serveActor() error {
	endpoint, err := runnerEndpoint(os.Getenv("AGY_RUNNER_URL"))
	if err != nil {
		return err
	}
	if err := config.MaterializeFromBootstrap(context.Background(), "/config"); err != nil {
		return err
	}
	compiled, err := config.LoadAgentConfig("/config/config.json")
	if err != nil {
		return err
	}
	runtime := config.ProcessConfig(compiled)
	logger, err := logging.New(os.Stderr, cmp.Or(runtime.LogLevel, "info"))
	if err != nil {
		return err
	}
	executor := &actorExecutor{
		endpoint:     endpoint,
		stateDir:     "/data",
		instructions: strings.TrimSpace(compiled.GetAgent().GetInstruction()),
		client: &http.Client{
			Timeout:       turnTimeout + 10*time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	application, err := app.New(app.AppConfig{
		ControlPlaneURL:  runtime.ControlPlaneUrl,
		MaxContentLength: runtime.MaxContentLength,
		AgentCard:        a2a.AgentCard{Name: "agy", Version: "1", Capabilities: a2a.AgentCapabilities{Streaming: true}},
		Port:             fmt.Sprint(cmp.Or(runtime.GetPort(), 80)),
		AppName:          cmp.Or(runtime.Name, "agy"),
		Logger:           logger,
	}, executor)
	if err != nil {
		return err
	}
	return application.Run()
}
