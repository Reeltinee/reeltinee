package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Preferring a streamed copy to avoid a conversion, and low data mode.
//
// With the server's prefer-streamed setting on (REELTINEE_PREFER_STREAMED,
// prefer_streamed under the admin's playback settings; off by default),
// a film or episode of a media library that has streamed copies plays:
//
//  1. its owned copy, when that plays without a video conversion: direct,
//     a remux, or a transcode of its audio alone (cheap, on the CPU), or
//     the new player's own decode of the file;
//  2. otherwise, a streamed copy that plays without a video conversion
//     and is at least as good as the conversion would be: its resolution
//     class at least what the owned copy's conversion writes (the owned
//     picture's class, scaled down to the lower of the device's and the
//     server's limits as Decide scales it). It is chosen on what its name
//     says (resolution, codec, HDR: playback.MediaFromVersion) by Decide
//     for this device, the first such in AIOStreams's order, and the probe
//     once it is opened confirms it;
//  3. otherwise, the owned copy converted, as before.
//
// The owned copy is opened and probed first (step 1 is decided on its
// probe), and kept while the streamed copy is tried: a streamed copy that
// fails to open, fails its probe, would need a video conversion after
// all, or turns out smaller than the conversion, gives way to the owned
// conversion, never to an error. Only then does the ticket wait for the
// streamed search (streamedWait from the request's start, at most), so a
// play that needs no conversion is never held up by it.
//
// The preference applies only to Reeltinee's own choice: not to a version
// the request names (the viewer's pick, or the version an earlier ticket
// chose), a play the player asked converted (convert), one that names
// stream indexes of the owned file (audio, subtitle), a trailer, or a
// play that asks for the owned copy (owned: the player's fallback after
// a preferred streamed copy failed on the device).
//
// Low data mode (the play request's low_data) is the same rule under a
// cap of lowDataHeight and lowDataBitrate, which the server applies to
// the device's profile whatever the client sent: an owned copy within
// the cap that plays as it is wins; then a streamed copy within the cap
// that plays without a video conversion, its bitrate estimated from the
// size AIOStreams gives over the runtime (a stream with no size is never
// chosen); then the owned copy converted down to the cap. It follows
// the same server setting: with prefer_streamed off, low data mode only
// caps the owned copy.
//
// A streamed copy is relayed through the Reeltinee server like any remote
// stream (source.Stream.Remote: never direct), so the preference saves
// the server's GPU, not its upload.

// The low data cap: the tallest picture and the highest bitrate (bits a
// second) a low data play is given.
const (
	lowDataHeight  = 720
	lowDataBitrate = 4_000_000
)

// lowDataProfile is p held to the low data cap.
func lowDataProfile(p playback.DeviceProfile) playback.DeviceProfile {
	if p.MaxHeight == 0 || p.MaxHeight > lowDataHeight {
		p.MaxHeight = lowDataHeight
	}
	if p.MaxBitrate == 0 || p.MaxBitrate > lowDataBitrate {
		p.MaxBitrate = lowDataBitrate
	}
	return p
}

// lowDataRawLimit is lim with the low data cap: the new player doesn't
// decode a file over it.
func lowDataRawLimit(lim *RawLimit) *RawLimit {
	out := RawLimit{}
	if lim != nil {
		out = *lim
	}
	if out.MaxHeight == 0 || out.MaxHeight > lowDataHeight {
		out.MaxHeight = lowDataHeight
	}
	if out.MaxBitrate == 0 || out.MaxBitrate > lowDataBitrate {
		out.MaxBitrate = lowDataBitrate
	}
	return &out
}

// encodesVideo says whether plan converts the video (the GPU's work); a
// transcode of the audio alone does not, nor the new player's decode.
func (pl playPlan) encodesVideo() bool {
	return !pl.raw && pl.decision.Method == playback.Transcode && pl.decision.Video.Action == playback.Encode
}

// conversionClass is the resolution class the owned copy's conversion
// writes: its picture's class, scaled down to the decision's limit.
func conversionClass(m playback.MediaInfo, d playback.Decision) int {
	if m.Video == nil {
		return 0
	}
	c := playback.ResolutionClass(m.Video.Width, m.Video.Height)
	if d.Video.MaxHeight > 0 && c > d.Video.MaxHeight {
		c = d.Video.MaxHeight
	}
	return c
}

// preferStreamedOff says why the preference doesn't apply to the request,
// or "" if it does (see above).
func preferStreamedOff(lim PlaybackLimits, req PlayRequest, sv *streamedVersion, search *streamedSearch) string {
	switch {
	case !lim.PreferStreamed:
		return "the server's setting is off"
	case search == nil:
		return "the item has no streamed copies"
	case sv != nil:
		return "a streamed copy is playing"
	case req.Version != "":
		return "the request names a version"
	case req.Owned:
		return "the player asked for the owned copy"
	case req.Convert:
		return "the player asked for a conversion"
	case req.Audio != nil || req.Subtitle != nil:
		return "the request names the owned file's tracks"
	}
	return ""
}

// streamedBitrate estimates a stream's bitrate, in bits a second, from
// its size over the runtime; 0 when either is unknown.
func streamedBitrate(size int64, runtime time.Duration) int64 {
	if size <= 0 || runtime < time.Minute {
		return 0
	}
	return int64(float64(size) * 8 / runtime.Seconds())
}

// pickStreamed is the first of list that, by what its name says, the
// device described by p plays without a video conversion under o and
// that is at least as good as a conversion writing class ownedClass
// (with lowData, also within the cap by its size over runtime); nil and
// why each was passed over when none is.
func pickStreamed(list []streamedVersion, p playback.DeviceProfile, o playback.DecideOptions, ownedClass int,
	runtime time.Duration, lowData bool) (*streamedVersion, []string) {
	o.Audio, o.Subtitle, o.Convert = nil, nil, false
	o.NoDirect = "the source relays this item from a remote host"
	var why []string
	pass := func(sv streamedVersion, format string, a ...any) {
		why = append(why, sv.id+": "+fmt.Sprintf(format, a...))
	}
	for i := range list {
		sv := list[i]
		v := sv.meta
		// Release names are dotted, as streamedVersionLabel reads them.
		v.Name = releaseWords.Replace(v.Name)
		v.Remote = true
		v.Bitrate = streamedBitrate(v.Size, runtime)
		if lowData && v.Bitrate == 0 {
			pass(sv, "its size is unknown")
			continue
		}
		m, ok := playback.MediaFromVersion(v)
		if !ok {
			pass(sv, "its name doesn't say its codec")
			continue
		}
		class := playback.ResolutionClass(m.Video.Width, m.Video.Height)
		if class == 0 {
			pass(sv, "its name doesn't say its resolution")
			continue
		}
		d, err := playback.Decide(m, true, p, o)
		if err != nil || d.Video.Action != playback.Copy {
			pass(sv, "its video would be converted too")
			continue
		}
		if class < ownedClass {
			pass(sv, "%dp is less than the conversion's %dp", class, ownedClass)
			continue
		}
		if lowData && v.Bitrate > lowDataBitrate {
			pass(sv, "about %.1f Mbps is over the low data cap", float64(v.Bitrate)/1e6)
			continue
		}
		return &list[i], why
	}
	return nil, why
}

// streamedFallsShort says why a streamed copy, probed as pl, may not
// replace the owned copy's conversion writing class ownedClass, or "" if
// it may. With ownedSubtitle (the owned copy shows a subtitle in the
// viewer's language) it must have one too.
func streamedFallsShort(pl playPlan, ownedClass int, ownedSubtitle, lowData bool) string {
	m := pl.media
	switch {
	case pl.encodesVideo():
		return "its video would be converted too"
	case m.Video == nil:
		return "it has no video"
	case ownedSubtitle && pl.subtitle == nil:
		return "it has no subtitle in the viewer's language"
	}
	if class := playback.ResolutionClass(m.Video.Width, m.Video.Height); class < ownedClass {
		return fmt.Sprintf("%dp is less than the conversion's %dp", class, ownedClass)
	}
	if lowData && m.Bitrate > lowDataBitrate {
		return fmt.Sprintf("%.1f Mbps is over the low data cap", float64(m.Bitrate)/1e6)
	}
	return ""
}

// preferStreamed tries a streamed copy in place of converting the owned
// copy, planned as plan: it waits for the streamed
// search (until its deadline), picks one (pickStreamed), opens and probes
// it, and plans it (plan). ok is true when it plays instead: the caller
// then owns its probe, and lets go of the owned one. On anything else
// the owned copy plays, as planned; gone is true when the client went
// away meanwhile.
func (s *Service) preferStreamed(r *http.Request, a *access, ref source.Ref, search *streamedSearch, plan playPlan,
	lowData bool, replan func(probed) (playPlan, error)) (pr probed, pl playPlan, sv *streamedVersion, ok, gone bool) {
	ownedClass := conversionClass(plan.media, plan.decision)
	start := time.Now()
	list := search.wait(streamedWait)
	waited := time.Since(start).Round(time.Millisecond)
	if len(list) == 0 {
		s.log.Info("prefer streamed: no streamed copy in time, converting the owned copy", "item", ref.String(), "waited", waited,
			"low_data", lowData)
		return probed{}, playPlan{}, nil, false, false
	}
	runtime := plan.media.Duration
	pick, passed := pickStreamed(list, plan.profile, plan.opts, ownedClass, runtime, lowData)
	if pick == nil {
		s.log.Info("prefer streamed: none plays without a video conversion, converting the owned copy", "item", ref.String(),
			"streamed", len(list), "passed_over", passed, "conversion", fmt.Sprintf("%dp", ownedClass), "waited", waited, "low_data", lowData)
		return probed{}, playPlan{}, nil, false, false
	}
	p2, f := s.probeStreamed(r, a, ref, pick, runtime)
	switch {
	case f != nil && f.status == 0:
		return probed{}, playPlan{}, nil, false, true
	case f != nil:
		s.log.Warn("prefer streamed: the streamed copy failed, converting the owned copy", "item", ref.String(), "version", pick.id,
			"error", f.code, "low_data", lowData)
		return probed{}, playPlan{}, nil, false, false
	}
	pl2, err := replan(p2)
	why := ""
	if err != nil {
		why = "the device can't play it: " + err.Error()
	} else {
		why = streamedFallsShort(pl2, ownedClass, plan.subtitle != nil, lowData)
	}
	if why != "" {
		p2.revoke()
		s.log.Info("prefer streamed: the probe passed the streamed copy over, converting the owned copy", "item", ref.String(),
			"version", pick.id, "why", why, "low_data", lowData)
		return probed{}, playPlan{}, nil, false, false
	}
	s.log.Info("prefer streamed: playing a streamed copy rather than converting the owned one", "item", ref.String(),
		"version", pick.id, "label", pick.label, "method", pl2.decision.Method, "conversion", fmt.Sprintf("%dp", ownedClass),
		"owned_reasons", plan.decision.Reasons, "waited", waited, "low_data", lowData, "passed_over", passed)
	return p2, pl2, pick, true, false
}

// rawOverCap says why a file is past the height or bitrate in lim (low
// data mode's cap), or "" if it isn't or either is unknown.
func rawOverCap(m playback.MediaInfo, lim *RawLimit) string {
	if lim == nil || m.Video == nil {
		return ""
	}
	if lim.MaxHeight > 0 && m.Video.Height > lim.MaxHeight {
		return fmt.Sprintf("%dp is over the %dp cap", m.Video.Height, lim.MaxHeight)
	}
	rate := m.Video.Bitrate
	if m.Bitrate > rate {
		rate = m.Bitrate
	}
	if lim.MaxBitrate > 0 && rate > lim.MaxBitrate {
		return fmt.Sprintf("%.1f Mbps is over the %.1f Mbps cap", float64(rate)/1e6, float64(lim.MaxBitrate)/1e6)
	}
	return ""
}
