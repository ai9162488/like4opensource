package selfupdate

import (
	"os/exec"
	"syscall"
)

// Process creation flags: no console, and not tied to the app's console
// group, so the installer keeps running after the app quits.
const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

// installerCmdLine is the full command line: the quoted installer path,
// then InstallerArgs (Windows paths never contain a quote).
func installerCmdLine(installerPath, dir string) string {
	return `"` + installerPath + `" ` + InstallerArgs(dir)
}

func installerCommand(installerPath, dir string) *exec.Cmd {
	cmd := exec.Command(installerPath)
	// exec would quote "/D=C:\Program Files\..." and NSIS would read the
	// quotes as part of the folder, so the command line is set as is.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       installerCmdLine(installerPath, dir),
		CreationFlags: detachedProcess | createNewProcessGroup,
		HideWindow:    true,
	}
	return cmd
}
