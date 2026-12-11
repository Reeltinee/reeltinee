package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/reeltinee/reeltinee/internal/ratings"
)

// Background work across servers.
//
// Of the servers sharing a Postgres database, the leading one (see
// store.Cluster) runs what must run once: catalog indexing, ratings, the
// DVR sync and retention, Reeltinee's recorder, guide fetches' writes and
// matching, and the sweeps. Every server serves requests, so a request
// that asks for such work ("index this source", "a recording was
// scheduled") does what it would alone and wakes the others too, for
// whichever leads. On SQLite the one server leads and wakes go nowhere.

// The wakes servers send one another.
const (
	wakeCatalog   = "catalog"   // arg: a source to index now
	wakeSchedule  = "schedule"  // arg: a source whose index schedule changed
	wakeDVR       = "dvr"       // sync with the recorders now
	wakeRecorder  = "recorder"  // the recorder's schedule changed
	wakeGuides    = "guides"    // guide sources changed; arg: a guide to fetch now, or ""
	wakeRatings   = "ratings"   // arg: the rating keys wanted, as JSON
	wakeFleet     = "fleet"     // arg: a server that should rewrite its plays now (fleet.go)
	wakeMatch     = "match"     // match channels to guides again
	wakeConfig    = "config"    // arg: what an admin changed (configSources, ...)
	wakeDownloads = "downloads" // a copy was queued or deleted (downloads.go)
)

// What a wakeConfig says changed, each kept in memory on every server.
const (
	configSources  = "sources"  // the sources (the registry)
	configSettings = "settings" // the playback settings
	configLineup   = "lineup"   // the lineup's guide settings
	configRecheck  = "recheck"  // who may play what: plays are checked again
)

// configTTL bounds how long a server keeps settings another one changed
// when the wake was lost: every server re-reads them this often.
const configTTL = time.Minute

// leads reports whether this server runs the background work.
func (s *Service) leads() bool { return s.cluster.Leading() }

// handleWakes acts on the wakes of other servers.
func (s *Service) handleWakes() {
	c := s.cluster
	if !c.Shared() {
		return
	}
	c.Handle(wakeCatalog, func(id string) {
		// A source just added or changed is loaded before it is indexed:
		// its config wake may not have been handled yet.
		go func() {
			s.configWoken(context.Background(), configSources)
			s.sched.Trigger(id)
		}()
	})
	c.Handle(wakeSchedule, func(id string) { s.sched.Reschedule(id) })
	c.Handle(wakeDVR, func(string) { s.dvr.poke() })
	c.Handle(wakeRecorder, func(string) {
		if s.native != nil {
			s.native.Poke()
		}
	})
	c.Handle(wakeDownloads, func(string) {
		select {
		case s.dl.wake <- struct{}{}:
		default:
		}
	})
	c.Handle(wakeGuides, func(id string) { go s.guidesWoken(id) })
	c.Handle(wakeConfig, func(what string) { go s.configWoken(context.Background(), what) })
	// Wakes sent while this server's lease connection was down are lost:
	// reload what they carry that lives in memory here.
	c.OnReconnect(func() {
		// guidesWoken reloads the guides and fixes; configWoken the rest.
		go s.guidesWoken("")
		go func() {
			ctx := context.Background()
			s.configWoken(ctx, configSources)
			s.configWoken(ctx, configSettings)
			s.Recheck()
		}()
		s.dvr.poke()
		if s.native != nil {
			s.native.Poke()
		}
		s.pokeDownloads()
	})
	c.Handle(wakeMatch, func(string) {
		if s.leads() {
			s.matchSoon()
		}
	})
	c.Handle(wakeFleet, func(instance string) {
		if s.fleet != nil && instance == s.fleet.instance {
			s.fleet.changed()
		}
	})
	c.Handle(wakeRatings, func(arg string) {
		if s.ratings == nil {
			return
		}
		var keys []ratings.Key
		if json.Unmarshal([]byte(arg), &keys) == nil {
			s.ratings.Want(keys...)
		}
	})
}

// triggerIndex asks for a source to be indexed as soon as a slot is free,
// on whichever server leads.
func (s *Service) triggerIndex(sourceID string) {
	s.sched.Trigger(sourceID)
	s.cluster.Wake(wakeCatalog, sourceID)
}

// rescheduleIndex has the leading server plan a source's next index from
// its new schedule now, not from its next run.
func (s *Service) rescheduleIndex(sourceID string) {
	s.sched.Reschedule(sourceID)
	s.cluster.Wake(wakeSchedule, sourceID)
}

// wantRatings asks the leading server to fetch scores for keys.
func (s *Service) wantRatings(keys ...ratings.Key) {
	if s.ratings == nil || !s.ratings.Enabled() || len(keys) == 0 {
		return
	}
	s.ratings.Want(keys...)
	if s.cluster.Shared() && !s.leads() {
		// A page's worth; the leader's own plan finds the rest in time.
		b, _ := json.Marshal(keys[:min(len(keys), 60)])
		s.cluster.Wake(wakeRatings, string(b))
	}
}

// configWoken reloads what another server changed: the sources, the
// playback settings or the lineup's guide settings, or checks plays again
// (configRecheck). A reload that finds nothing changed does nothing.
func (s *Service) configWoken(parent context.Context, what string) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if what == configRecheck {
		s.Recheck()
		return
	}
	if what == "" || what == configSources {
		changed, err := s.reg.reload(ctx)
		if err != nil {
			s.log.Warn("reloading sources another server changed", "err", err)
		} else if changed {
			// Plays of sources rebuilt or removed end, as on the server
			// that changed them.
			s.Recheck()
		}
	}
	if what == "" || what == configSettings {
		if err := s.reloadSettings(ctx); err != nil {
			s.log.Warn("reloading playback settings another server changed", "err", err)
		}
	}
	if what == configLineup && s.gm != nil {
		// The guide sources and their fixes are read again, and what the
		// guide keys resolved to is worked out again.
		if err := s.loadGuides(ctx); err != nil {
			s.log.Warn("reloading guide settings another server changed", "err", err)
		}
		s.gm.gen.Add(1)
		if s.guideHook != nil {
			s.guideHook()
		}
		// A hidden or moved channel may no longer be someone's to play.
		s.Recheck()
	}
}

// RunConfig re-reads, every configTTL, the sources and playback settings
// an admin may have changed on another server sharing the database, in
// case its wake was lost. (The lineup's derived guide indexes expire on
// their own within derivedTTL, and the recheck runs every minute anyway.)
// With one server it returns at once.
func (s *Service) RunConfig(ctx context.Context) {
	if !s.cluster.Shared() {
		return
	}
	t := time.NewTicker(configTTL)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.configWoken(ctx, "")
		}
	}
}
