//go:build !linux && !darwin

package tools

import (
	"errors"
	"os"
	"os/exec"
)

const durableJobsSupported = false

func prepareDetachedJob(*exec.Cmd) {}

func lockShellJob(string) (*os.File, error) {
	return nil, errors.New("durable shell jobs are unavailable")
}
