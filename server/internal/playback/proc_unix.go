//go:build unix

package playback

import (
	"os"
	"os/exec"
	"syscall"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateGroup asks the process's group to stop. A group paused by
// PauseGroup is continued too, so it acts on the SIGTERM rather than
// waiting out the grace for SIGKILL.
func terminateGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
		return p.Signal(syscall.SIGTERM)
	}
	syscall.Kill(-p.Pid, syscall.SIGCONT)
	return nil
}

// PauseGroup stops the process's group (SIGSTOP) until ResumeGroup: a
// background conversion that is too far ahead of its uploads waits for
// them rather than filling the scratch disk.
func PauseGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	return syscall.Kill(-p.Pid, syscall.SIGSTOP)
}

// ResumeGroup continues a group PauseGroup stopped.
func ResumeGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	return syscall.Kill(-p.Pid, syscall.SIGCONT)
}

// killGroup kills what is left of the process's group. The group ID is
// the leader's PID; it can only be reused once every member is gone.
func killGroup(p *os.Process) {
	if p != nil {
		syscall.Kill(-p.Pid, syscall.SIGKILL)
	}
}
