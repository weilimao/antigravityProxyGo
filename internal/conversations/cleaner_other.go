//go:build !windows

package conversations

import "os/exec"

func configureHiddenProcess(_ *exec.Cmd) {}
