package metrics

import (
	"errors"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lgldsilva/jackui/internal/nodestatus"
)

var (
	dhtNodesDesc = prometheus.NewDesc("jackui_dht_nodes",
		"Responsive DHT nodes; absent when unknown or the DHT is off", nil, nil)
	portStateDesc = prometheus.NewDesc("jackui_peer_port_state",
		"Whether peers can reach the BitTorrent port: 1 for the current state", []string{"state"}, nil)
	diskFreeDesc = prometheus.NewDesc("jackui_download_disk_free_bytes",
		"Free space of the download disk; absent when unknown", nil, nil)
)

// nodeCollector reads the node on each scrape. An unknown figure exports no
// sample, so an alert on a low value never fires on missing data.
type nodeCollector struct{ status func() nodestatus.Status }

func (nodeCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- dhtNodesDesc
	ch <- portStateDesc
	ch <- diskFreeDesc
}

func (n nodeCollector) Collect(ch chan<- prometheus.Metric) {
	s := n.status()
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	if s.DHTNodes != nil {
		gauge(dhtNodesDesc, float64(*s.DHTNodes))
	}
	if s.FreeBytes != nil {
		gauge(diskFreeDesc, float64(*s.FreeBytes))
	}
	for _, state := range nodestatus.PortStates {
		v := 0.0
		if state == s.Port {
			v = 1
		}
		gauge(portStateDesc, v, string(state))
	}
}

// RegisterNodeStatus exports the node's DHT, port and disk state. status must
// answer without blocking (nodestatus.Probe). Registering twice is a no-op.
func RegisterNodeStatus(status func() nodestatus.Status) error {
	err := prometheus.Register(nodeCollector{status: status})
	var are prometheus.AlreadyRegisteredError
	if errors.As(err, &are) {
		return nil
	}
	return err
}
