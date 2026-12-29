package main

import (
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
)

// Only an edge hands the listings of whoever hides something to the primary.
func TestPublicationCurtainRelaysOnlyOnAnEdge(t *testing.T) {
	deps := routerDeps(t, config.NodeConfig{})
	deps.publication = &publicationApp{}
	if c := publicationCurtainOf(deps); c.Relay != nil {
		t.Error("the primary judges by itself")
	}
	deps.edgeRelay = func(*gin.Context) {}
	if c := publicationCurtainOf(deps); c.Relay == nil || c.HidesAny == nil {
		t.Error("an edge must relay what it cannot judge")
	}
}
