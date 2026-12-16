package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jodacame/fluxtorrent/internal/config"
)

// A client that does not know a newer setting (an older UI, a script) sends
// the settings without it: the stored value must stay, not reset to zero.
func TestDecodeSettingsKeepsFieldsTheClientDoesNotSend(t *testing.T) {
	cur := config.Defaults()
	var body map[string]any
	raw, _ := json.Marshal(cur)
	_ = json.Unmarshal(raw, &body)
	delete(body["seed"].(map[string]any), "privateDownloadAll")
	body["seed"].(map[string]any)["enabled"] = true
	raw, _ = json.Marshal(body)

	got, err := decodeSettings(strings.NewReader(string(raw)), cur)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Seed.PrivateDownloadAll {
		t.Fatal("privateDownloadAll was reset by a body that did not mention it")
	}
	if !got.Seed.Enabled {
		t.Fatal("a field the body did send was not applied")
	}
}

// Decoding never writes into the live settings' tracker list.
func TestDecodeSettingsDoesNotTouchTheCurrentTrackers(t *testing.T) {
	cur := config.Defaults()
	first := cur.Trackers.List[0]
	if _, err := decodeSettings(strings.NewReader(`{"trackers":{"list":["udp://x.invalid:1"]}}`), cur); err != nil {
		t.Fatal(err)
	}
	if cur.Trackers.List[0] != first {
		t.Fatal("decoding changed the caller's tracker list")
	}
}
