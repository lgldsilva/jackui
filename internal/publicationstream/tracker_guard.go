package publicationstream

import (
	"github.com/lgldsilva/jackui/internal/netguard"
)

// The swarm client's tracker guards live in netguard now (shared with the
// main streamer client, #350): every dial is re-validated at connect time
// and every UDP announce packet is checked against the destination IP.
var errPrivateTracker = netguard.ErrTrackerRefused

var guardedTrackerDial = netguard.TrackerDialContext(nil)

var guardedListenPacket = netguard.TrackerListenPacket(nil)
