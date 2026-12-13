//go:build !windows

package selfupdate

import (
	"os/exec"
	"strings"
)

// installerCommand: the installer is a Windows program; other systems only
// build the command so the package compiles and tests run.
func installerCommand(installerPath, dir string) *exec.Cmd {
	return exec.Command(installerPath, strings.Fields(InstallerArgs(dir))...)
}
