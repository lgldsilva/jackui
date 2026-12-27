package main

import (
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/streamer"
	"testing"
)

func TestGoalPrimary(t *testing.T) {
	deps := &appDeps{cfg: &config.Config{}, streamSrv: streamer.NewForTesting(), db: dbtest.NewDB(t)}
	deps.cfg.Node.Role = config.NodeRoleEdge
	if seedGoalsEnabled(deps) {
		t.Fatal("edge watcher")
	}
	deps.cfg.Node.Role = ""
	if !seedGoalsEnabled(deps) {
		t.Fatal("primary requires Drive")
	}
}
