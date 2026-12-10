package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationnodes"
)

// PublicationNodes lists the nodes a direct publication may be sent to
// (publicationnodes.Store).
type PublicationNodes interface {
	List(ctx context.Context) ([]publicationnodes.Node, error)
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

// registerPublicationNodes mounts GET /nodes. Only a caller granted at least
// one Drive destination (someone who can publish) sees the nodes; anyone
// else gets an empty list.
func registerPublicationNodes(p *gin.RouterGroup, deps PublicationUserDeps) {
	p.GET("/nodes", func(c *gin.Context) {
		ctx := c.Request.Context()
		granted, err := deps.Destinations.GrantedTo(ctx, c.GetInt64(publicationUserKey))
		if err != nil {
			publicationInternal(c, err)
			return
		}
		out := []publicationNodeView{}
		if len(granted) == 0 {
			c.JSON(http.StatusOK, out)
			return
		}
		list, err := deps.Nodes.List(ctx)
		if err != nil {
			publicationInternal(c, err)
			return
		}
		for _, n := range list {
			out = append(out, publicationNodeView{ID: n.ID, Online: n.Online, LastSeen: n.LastSeen, Self: n.ID == deps.NodeID})
		}
		c.JSON(http.StatusOK, out)
	})
}
