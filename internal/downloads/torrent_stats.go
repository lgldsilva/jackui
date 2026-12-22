package downloads

import "time"

// TorrentStats is what the transfers table shows about a whole torrent. A
// field that is not known is absent, never 0: 0 means a measured zero.
type TorrentStats struct {
	AddedAt     *time.Time `json:"addedAt,omitempty"`     // the first of its rows
	CompletedAt *time.Time `json:"completedAt,omitempty"` // the last of its rows, once all are

	// Over the torrent's life on every node, since TotalsSince.
	TotalDownloaded *int64     `json:"totalDownloaded,omitempty"`
	TotalUploaded   *int64     `json:"totalUploaded,omitempty"`
	ActiveSeconds   *int64     `json:"activeSeconds,omitempty"`
	SeedingSeconds  *int64     `json:"seedingSeconds,omitempty"`
	LastActivityAt  *time.Time `json:"lastActivityAt,omitempty"`
	SeenCompleteAt  *time.Time `json:"seenCompleteAt,omitempty"`
	TotalsSince     *time.Time `json:"totalsSince,omitempty"`

	// Only while this node has the torrent loaded.
	SessionDownloaded *int64 `json:"sessionDownloaded,omitempty"`
	SessionUploaded   *int64 `json:"sessionUploaded,omitempty"`
	ConnectedSeeds    *int   `json:"connectedSeeds,omitempty"`
	ConnectedPeers    *int   `json:"connectedPeers,omitempty"` // seeds not included
	Private           *bool  `json:"private,omitempty"`

	// The last swarm probe.
	SwarmSeeds     *int       `json:"swarmSeeds,omitempty"`
	SwarmPeers     *int       `json:"swarmPeers,omitempty"`
	SwarmCheckedAt *time.Time `json:"swarmCheckedAt,omitempty"`
}

// AssignTorrentStats sets TorrentStats on the first row of each torrent in
// list, which must hold all its rows. One row only: a pack is thousands of rows
// and repeating the object on each would grow every poll with its files. stats
// is asked once per owner and torrent and may leave AddedAt/CompletedAt out.
func AssignTorrentStats(list []Download, stats func(userID int, infoHash string) TorrentStats) {
	type group struct {
		first     int
		added     time.Time
		completed time.Time
		open      bool // some row is not completed
	}
	groups := make(map[stateKey]*group)
	for i := range list {
		d := &list[i]
		k := stateKeyOf(*d)
		g := groups[k]
		if g == nil {
			g = &group{first: i, added: d.CreatedAt}
			groups[k] = g
		}
		if d.CreatedAt.Before(g.added) {
			g.added = d.CreatedAt
		}
		if d.Status != StatusCompleted || d.CompletedAt == nil {
			g.open = true
		} else if d.CompletedAt.After(g.completed) {
			g.completed = *d.CompletedAt
		}
	}
	for k, g := range groups {
		st := stats(k.userID, k.infoHash)
		st.AddedAt = &g.added
		if !g.open {
			st.CompletedAt = &g.completed
		}
		list[g.first].TorrentStats = &st
	}
}
