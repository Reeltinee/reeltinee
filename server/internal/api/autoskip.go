package api

import (
	"context"
	"slices"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Auto-skip.
//
// Players offer a Skip intro button in an intro the source knows of
// (Ticket.Segments). With auto-skip on, they skip it by themselves instead,
// with a short notice that offers to go back. The server's setting
// (REELTINEE_AUTO_SKIP_INTROS, or an admin's override, auto_skip_intros) is
// the default; each person's preference auto_skip_intros ("default", "on"
// or "off") overrides it. The ticket says what the player is to skip
// (Ticket.AutoSkip), so every player reads one answer.

// Values of the auto_skip_intros preference.
const (
	autoSkipDefault = "default"
	autoSkipOn      = "on"
	autoSkipOff     = "off"
)

// autoSkipIntros is whether intros are skipped for someone whose
// preference is pref, when the server's default is def.
func autoSkipIntros(pref string, def bool) bool {
	switch pref {
	case autoSkipOn:
		return true
	case autoSkipOff:
		return false
	}
	return def
}

// autoSkipFor is a ticket's AutoSkip: "intro" when the item has an intro
// and profileID's setting, under the limits lim, is on. A series' first
// episode is left alone: someone starting the show sees its intro once.
// An error reading the preferences skips nothing; it never fails a play.
func (s *Service) autoSkipFor(ctx context.Context, profileID string, lim PlaybackLimits, segs []Segment, detail func() source.Detail) []string {
	// Only the source's own intro is skipped by itself: one from a
	// community database (Credit) shows its button and waits for a press.
	if !slices.ContainsFunc(segs, func(sg Segment) bool { return sg.Type == "intro" && sg.Credit == "" }) {
		return nil
	}
	p, err := s.preferences(ctx, s.st.R, profileID)
	if err != nil {
		s.log.Warn("playback: preferences unreadable; no auto-skip", "profile", profileID, "err", err)
		return nil
	}
	if !autoSkipIntros(p.AutoSkipIntros, lim.AutoSkipIntros) {
		return nil
	}
	if d := detail(); d.Kind == source.KindEpisode && d.Season == 1 && d.Number == 1 {
		return nil
	}
	return []string{"intro"}
}

// autoSkipDefaultNow is the server's auto-skip default in force.
func (s *Service) autoSkipDefaultNow() bool {
	if s.pb != nil {
		return s.pb.Limits().AutoSkipIntros
	}
	return s.limitDefaults().AutoSkipIntros
}
