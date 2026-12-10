package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// PublicationNodes lists the known publication nodes (nodelease.Store).
type PublicationNodes interface {
	List(ctx context.Context) ([]nodelease.NodeStatus, error)
}

// publicationNodeView is one node of the picker: its name, whether a live
// instance holds it, when it last renewed, and whether it is the node
// serving this request ("automatic" runs there).
type publicationNodeView struct {
	ID       string    `json:"id"`
	Online   bool      `json:"online"`
	LastSeen time.Time `json:"lastSeen"`
	Self     bool      `json:"self"`
}

func registerPublicationNodes(p *gin.RouterGroup, nodes PublicationNodes, self string) {
	p.GET("/nodes", func(c *gin.Context) {
		list, err := nodes.List(c.Request.Context())
		if err != nil {
			publicationInternal(c, err)
			return
		}
		out := make([]publicationNodeView, 0, len(list))
		for _, n := range list {
			out = append(out, publicationNodeView{ID: n.ID, Online: n.Online, LastSeen: n.LastSeen, Self: n.ID == self})
		}
		c.JSON(http.StatusOK, out)
	})
}
