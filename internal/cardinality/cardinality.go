// Package cardinality bounds the number of peers each source is labeled with, so that a host
// talking to many addresses (a scanner, a crawler, a busy gateway) cannot create an unbounded
// number of Prometheus series.
//
// Each source gets up to N peer slots. A peer takes a free slot the first time it is seen and
// keeps it while it stays active; peers seen while every slot is taken are reported as "other".
// A slot is released when its peer has been idle for the idle timeout. The N peers labeled
// are therefore the first N among those currently active, and a burst of new peers (a port scan)
// can only take the free slots, never the slots of peers already labeled.
package cardinality

import "time"

// Guard tracks peer slots per source. It is not safe for concurrent use.
type Guard[K comparable] struct {
	max     int
	sources map[K]map[K]time.Time // source -> peer -> last seen
}

// New returns a guard allowing maxPeers peers per source. maxPeers 0 means no limit.
func New[K comparable](maxPeers int) *Guard[K] {
	return &Guard[K]{max: maxPeers, sources: map[K]map[K]time.Time{}}
}

// Allow reports whether peer may be labeled for source, and records that it was seen at now.
func (g *Guard[K]) Allow(source, peer K, now time.Time) bool {
	if g.max <= 0 {
		return true
	}
	peers, ok := g.sources[source]
	if !ok {
		peers = map[K]time.Time{}
		g.sources[source] = peers
	}
	if _, ok := peers[peer]; !ok && len(peers) >= g.max {
		return false
	}
	peers[peer] = now
	return true
}

// Expire releases the slots of peers not seen since before.
func (g *Guard[K]) Expire(before time.Time) {
	for source, peers := range g.sources {
		for peer, seen := range peers {
			if seen.Before(before) {
				delete(peers, peer)
			}
		}
		if len(peers) == 0 {
			delete(g.sources, source)
		}
	}
}

// Len returns the number of peers holding a slot, across all sources.
func (g *Guard[K]) Len() int {
	n := 0
	for _, peers := range g.sources {
		n += len(peers)
	}
	return n
}
