//go:build !unix

package publicationstream

import "os"

// allocatedOf cannot tell the allocated bytes here: nothing is discounted
// and the reservation charges the whole Capacity (conservative).
func allocatedOf(os.FileInfo) int64 { return 0 }
