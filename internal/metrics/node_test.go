package metrics

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/lgldsilva/jackui/internal/nodestatus"
)

func TestNodeCollector(t *testing.T) {
	free, nodes := int64(2048), int64(0)
	for name, tc := range map[string]struct {
		status nodestatus.Status
		want   string
	}{
		"known": {nodestatus.Status{FreeBytes: &free, DHTNodes: &nodes, Port: nodestatus.PortReachable}, `
# HELP jackui_dht_nodes Responsive DHT nodes; absent when unknown or the DHT is off
# TYPE jackui_dht_nodes gauge
jackui_dht_nodes 0
# HELP jackui_download_disk_free_bytes Free space of the download disk; absent when unknown
# TYPE jackui_download_disk_free_bytes gauge
jackui_download_disk_free_bytes 2048
# HELP jackui_peer_port_state Whether peers can reach the BitTorrent port: 1 for the current state
# TYPE jackui_peer_port_state gauge
jackui_peer_port_state{state="reachable"} 1
jackui_peer_port_state{state="unreachable"} 0
jackui_peer_port_state{state="unknown"} 0
`},
		"unknown exports no figure": {nodestatus.Status{Port: nodestatus.PortUnknown}, `
# HELP jackui_peer_port_state Whether peers can reach the BitTorrent port: 1 for the current state
# TYPE jackui_peer_port_state gauge
jackui_peer_port_state{state="reachable"} 0
jackui_peer_port_state{state="unreachable"} 0
jackui_peer_port_state{state="unknown"} 1
`},
	} {
		c := nodeCollector{status: func() nodestatus.Status { return tc.status }}
		if err := testutil.CollectAndCompare(c, strings.NewReader(tc.want)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRegisterNodeStatusTwice(t *testing.T) {
	status := func() nodestatus.Status { return nodestatus.Status{Port: nodestatus.PortUnknown} }
	for range 2 {
		if err := RegisterNodeStatus(status); err != nil {
			t.Fatal(err)
		}
	}
	if !hasSeries(scrape(t, newMetricsRouter()), `jackui_peer_port_state{state="unknown"}`) {
		t.Error("node state missing from the scrape")
	}
}
