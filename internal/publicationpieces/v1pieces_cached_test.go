package publicationpieces

import (
	"errors"
	"strings"
	"testing"
)

// TestBindAcceptsTheStreamersCachedV1Document: the streamer re-serializes
// every cached .torrent through the library, which writes an EMPTY
// `piece layers` dictionary (plus announce-list and url-list) even for a pure
// v1 torrent. An empty dictionary carries no v2 data and the info dict is
// still validated as pure v1, so the document must bind; refusing it made
// every publication of an activated torrent fail on a real node.
func TestBindAcceptsTheStreamersCachedV1Document(t *testing.T) {
	doc := []byte("d13:announce-listll4:udp:ee4:info" + oneFileInfo + "12:piece layersde8:url-listlee")
	hash := rawHash(oneFileInfo)
	b, err := BindV1File(doc, hash, 0, 8)
	if err != nil || b == nil {
		t.Fatalf("binding the streamer's cached v1 document: %v", err)
	}
}

// A NON-empty `piece layers` is v2 data and is still refused.
func TestBindStillRefusesNonEmptyPieceLayers(t *testing.T) {
	doc, hash := topDoc(t, "d4:info"+oneFileInfo+"12:piece layersd1:a1:bee", oneFileInfo)
	b, err := BindV1File(doc, hash, 0, 8)
	if err == nil || b != nil || !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "piece layers") {
		t.Fatalf("binding %+v err=%v, want the piece layers refusal", b, err)
	}
}
