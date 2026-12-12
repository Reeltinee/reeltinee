package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// How a player learns its ticket is no longer served (the apps rely on
// both codes):
//
//   - 410 ticket_gone: the server doesn't know the ticket (it restarted, the
//     ticket went idle, was ended at shutdown, or was never the caller's).
//     The player starts a new play at its position, with backoff.
//   - 409 ticket_ended: the server ended it on purpose (the same user's
//     newer play replaced it, an admin stopped it, the user lost access)
//     and remembers that for endedKeep. The player shows the message and
//     stops: starting again would undo the end, and two devices of one
//     account would keep replacing each other.

// endedKeep is how long a ticket ended on purpose answers ticket_ended;
// after it, or after a restart, it is ticket_gone.
const endedKeep = 6 * time.Hour

// maxEnded bounds the ended tickets remembered; the oldest go first.
const maxEnded = 10000

// endedMessages are the ends that answer ticket_ended, by endTicket's why,
// with what the player shows.
var endedMessages = map[string]string{
	"the user started another": "your account started another play, so this one stopped",
	"stopped by an admin":      "an admin stopped this play",
	"no longer allowed":        "you can no longer play this",
	"switched profile":         "this device switched profiles, so this play stopped",
}

// endedTicket is a ticket ended on purpose, as remembered.
type endedTicket struct {
	userID, message string
	at              time.Time
}

// rememberEndedLocked keeps t's end for ticket_ended when why is one of
// endedMessages. p.mu is held.
func (p *plays) rememberEndedLocked(t *ticket, why string, now time.Time) {
	msg, ok := endedMessages[why]
	if !ok {
		return
	}
	if p.ended == nil {
		p.ended = map[string]endedTicket{}
	}
	if len(p.ended) >= maxEnded {
		p.pruneEndedLocked(now, true)
	}
	p.ended[t.id] = endedTicket{userID: t.userID, message: msg, at: now}
}

// endedFor is how ticket id ended on purpose, if it did within endedKeep.
func (p *plays) endedFor(id string, now time.Time) (endedTicket, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.ended[id]
	if !ok || now.Sub(e.at) > endedKeep {
		return endedTicket{}, false
	}
	return e, true
}

// pruneEnded forgets ends older than endedKeep.
func (p *plays) pruneEnded(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneEndedLocked(now, false)
}

// pruneEndedLocked forgets ends older than endedKeep and, with full, the
// oldest half by count when that leaves the map at its bound.
func (p *plays) pruneEndedLocked(now time.Time, full bool) {
	for id, e := range p.ended {
		if now.Sub(e.at) > endedKeep {
			delete(p.ended, id)
		}
	}
	if !full || len(p.ended) < maxEnded {
		return
	}
	ids := make([]string, 0, len(p.ended))
	for id := range p.ended {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return p.ended[a].at.Compare(p.ended[b].at) })
	for _, id := range ids[:len(ids)/2] {
		delete(p.ended, id)
	}
}

// ticketGone answers 410 ticket_gone, or 409 ticket_ended for userID's
// ticket id that was ended on purpose (userID "" is anyone's: a signed URL
// whose signature was checked against the remembered user).
func (s *Service) ticketGone(w http.ResponseWriter, id, userID string) {
	if e, ok := s.plays.endedFor(id, time.Now()); ok && (userID == "" || e.userID == userID) {
		httpapi.Error(w, http.StatusConflict, "ticket_ended", e.message)
		return
	}
	ticketGone(w)
}

// ticketGone answers 410 ticket_gone.
func ticketGone(w http.ResponseWriter) {
	httpapi.Error(w, http.StatusGone, "ticket_gone", "this playback session has ended; start it again")
}
