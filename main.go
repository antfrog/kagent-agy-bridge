package main

import (
	"log"
	"os"
	"time"
)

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
		log.Fatal("usage: agy-bridge actor|runner")
	}
	var err error
	switch os.Args[1] {
	case "actor":
		err = serveActor()
	case "runner":
		err = serveRunner()
	default:
		log.Fatal("usage: agy-bridge actor|runner")
	}
	if err != nil {
		log.Fatal(err)
	}
}
