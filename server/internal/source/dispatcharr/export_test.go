package dispatcharr

import "time"

// SetChannelsMissAfter sets channelsMissAfter until the returned func runs.
func SetChannelsMissAfter(d time.Duration) (restore func()) {
	old := channelsMissAfter
	channelsMissAfter = d
	return func() { channelsMissAfter = old }
}
