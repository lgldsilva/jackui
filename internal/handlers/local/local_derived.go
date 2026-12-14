package local

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
)

// derivedPath names a file derived from abs (a thumbnail, an extracted
// subtitle). legacy is the name it has always had and stays the name without
// the service; with it on, the name also follows the exact source, like an HLS
// session. st may be nil: the file is then looked at here.
func derivedPath(c *gin.Context, legacy, abs string, st os.FileInfo) string {
	if legacy == "" || access.FromContext(c) == nil {
		return legacy
	}
	if st == nil {
		var err error
		if st, err = os.Stat(abs); err != nil {
			return legacy
		}
	}
	sum := sha256.Sum256([]byte(filepath.Base(legacy) + "|" + sourceID(abs, st)))
	return filepath.Join(filepath.Dir(legacy), fmt.Sprintf("%x%s", sum[:20], filepath.Ext(legacy)))
}
