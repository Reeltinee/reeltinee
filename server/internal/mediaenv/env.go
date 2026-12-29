// Package mediaenv prepares the environment of media processes.
package mediaenv

import "strings"

// Child is the server's environment as FFmpeg gets it: without Reeltinee's
// own settings (REELTINEE_*, among them the OIDC client secret and the first
// admin's password) or any variable whose name says it holds a secret (a
// source's credential named by its config, an agent token). FFmpeg parses
// whatever a provider sends; a flaw in a demuxer shouldn't hand it the
// server's secrets. The GPU's variables (NVIDIA_*, LIBVA_*, VK_*,
// CUDA_CACHE_PATH), PATH, HOME and TZ pass.
func Child(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if secretVar(name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// secretVar reports whether the variable called name is kept from FFmpeg.
func secretVar(name string) bool {
	n := strings.ToUpper(name)
	if strings.HasPrefix(n, "REELTINEE_") || strings.HasPrefix(n, "KLIEG_") {
		return true
	}
	for _, w := range []string{"SECRET", "PASSWORD", "PASSWD", "TOKEN", "CREDENTIAL", "API_KEY", "APIKEY", "PRIVATE_KEY"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return strings.HasSuffix(n, "_KEY") || strings.HasSuffix(n, "_URL")
}
