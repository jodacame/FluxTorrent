package engine

import (
	"slices"

	"github.com/anacrolix/torrent"

	"github.com/jodacame/fluxtorrent/internal/config"
)

// Auto-added public trackers (config.Trackers, opt-in). A bare infohash
// carries no tracker, so a torrent this client has never seen would depend on
// DHT alone, which often never answers. TorrServer adds its own list for the
// same reason, and players built for it (Moisa and others) send bare hashes.
//
// Private torrents (BEP27) never keep a public tracker: announcing them there
// would leak them outside their tracker. Their flag is only known once the
// metadata arrives, so:
//   - a link with no tracker of its own gets the list up front (it cannot be
//     found otherwise), and loses it as soon as the metadata says private;
//   - a link with trackers of its own (every private-tracker magnet or
//     .torrent has them) gets the list only after the metadata says public.

// withDefaultTrackers gives a link with no tracker of its own the configured
// list and returns what it added (nil when it added nothing).
func withDefaultTrackers(spec *torrent.TorrentSpec, cfg config.Trackers) []string {
	if !cfg.AutoAdd || len(cfg.List) == 0 || hasTrackers(spec) {
		return nil
	}
	added := slices.Clone(cfg.List)
	spec.Trackers = tiersOf(added)
	return added
}

// dropAddedTrackers removes the trackers withDefaultTrackers added, from the
// running torrent and from the spec (which a later re-add reuses). Used once
// the metadata says the torrent is private.
func dropAddedTrackers(t *torrent.Torrent, spec *torrent.TorrentSpec, added []string) {
	if len(added) == 0 {
		return
	}
	spec.Trackers = without(spec.Trackers, added)
	t.ModifyTrackers(without(t.Metainfo().AnnounceList, added))
}

// addPublicTrackers adds the list to a torrent whose metadata says it is
// public. Already-present trackers are kept as they are.
func addPublicTrackers(t *torrent.Torrent, cfg config.Trackers, private bool) {
	if private || !cfg.AutoAdd || len(cfg.List) == 0 {
		return
	}
	t.AddTrackers(tiersOf(cfg.List))
}

func hasTrackers(spec *torrent.TorrentSpec) bool {
	for _, tier := range spec.Trackers {
		if len(tier) > 0 {
			return true
		}
	}
	return false
}

// tiersOf puts each tracker in its own tier, so every one of them is announced
// to instead of being a fallback for the one before it.
func tiersOf(list []string) [][]string {
	tiers := make([][]string, 0, len(list))
	for _, u := range list {
		tiers = append(tiers, []string{u})
	}
	return tiers
}

// without returns tiers minus the given URLs, dropping tiers left empty.
func without(tiers [][]string, urls []string) [][]string {
	var out [][]string
	for _, tier := range tiers {
		var kept []string
		for _, u := range tier {
			if !slices.Contains(urls, u) {
				kept = append(kept, u)
			}
		}
		if len(kept) > 0 {
			out = append(out, kept)
		}
	}
	return out
}
