package main

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// The queue worker takes its AI client when it is built: built first, it never
// renamed anything.
func TestTheQueueWorkerGetsTheAIClient(t *testing.T) {
	deps := &appDeps{cfg: &config.Config{AI: config.AIConfig{Enabled: true,
		Providers: map[string]config.AIProvider{"ollama": {BaseURL: "http://127.0.0.1:1/v1"}},
		Chain:     []config.AIChainSlot{{Provider: "ollama", Model: "none"}}}}, db: dbtest.NewIsolatedDB(t), streamSrv: streamer.NewForTesting()}
	defer deps.runCleanup()
	initQueue(deps)
	if deps.downloadsWkr == nil {
		t.Fatal("no worker")
	}
	if !deps.downloadsWkr.RenamesWithAI() {
		t.Fatal("the worker was built before the AI client")
	}
}
