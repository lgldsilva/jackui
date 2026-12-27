package main

import "github.com/gin-gonic/gin"

// Series downloads run on the primary. Keep its indexer URLs and the
// confirmed metainfo cache together with the worker that reads them.
func seriesRoute(deps *appDeps, local gin.HandlerFunc) gin.HandlerFunc {
	if deps.edgeRelay != nil {
		return deps.edgeRelay
	}
	return local
}

func seriesSearchRoute(deps *appDeps, local gin.HandlerFunc) gin.HandlerFunc {
	preview := seriesRoute(deps, local)
	return func(c *gin.Context) {
		if c.Query("seriesPreview") == "1" {
			preview(c)
			return
		}
		local(c)
	}
}
