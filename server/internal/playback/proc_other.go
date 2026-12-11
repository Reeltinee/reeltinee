//go:build !unix

package playback

import (
	"os"
	"os/exec"
)

func setProcessGroup(*exec.Cmd) {}

func terminateGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	return p.Kill()
}

func killGroup(*os.Process) {}

// PauseGroup does nothing here: a background conversion runs ahead of its
// uploads.
func PauseGroup(*os.Process) error { return nil }

// ResumeGroup does nothing here.
func ResumeGroup(*os.Process) error { return nil }
