package main

import (
	"log"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/config"
)

// reclaimEncryptedLeftovers is the boot half of interrupted-write recovery:
// it deletes the staged containers and index temp files a crash left in every
// configured encrypted mount (atrestfs.ReclaimLeftovers). It must run before
// any writer of those mounts exists — the downloads worker, the migration
// runner and the HTTP routes (browser writes) — so nothing in flight is
// mistaken for a leftover. A failure is logged and boot continues: leftovers
// are never listed or resolved, they only hold disk space.
func reclaimEncryptedLeftovers(mounts []config.ExternalMount) int {
	total := 0
	for _, m := range mounts {
		if !m.Encrypt {
			continue
		}
		n, err := atrestfs.ReclaimLeftovers(m.Path)
		total += n
		if err != nil {
			log.Printf("at-rest: mount %q: reclaimed %d interrupted-write leftovers, some could not be removed: %v", m.Name, n, err)
			continue
		}
		if n > 0 {
			log.Printf("at-rest: mount %q: reclaimed %d interrupted-write leftovers", m.Name, n)
		}
	}
	return total
}
