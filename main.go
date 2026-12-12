package main

import (
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"time"
)

func contextHash(contextID string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(contextID)))
}

const (
	maxPromptBytes = 16 << 10
	maxReplyBytes  = 256 << 10
	turnTimeout    = 2 * time.Minute
)

type turn struct {
	ContextID string `json:"contextId"`
	SessionID string `json:"sessionId,omitempty"`
	Prompt    string `json:"prompt"`
}

type answer struct {
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: byo-cli-agents actor|runner")
	}
	var err error
	switch os.Args[1] {
	case "actor":
		err = serveActor()
	case "runner":
		err = serveRunner()
	default:
		log.Fatal("usage: byo-cli-agents actor|runner")
	}
	if err != nil {
		log.Fatal(err)
	}
}
