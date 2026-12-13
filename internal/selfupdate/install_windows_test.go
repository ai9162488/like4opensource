package selfupdate

import (
	"testing"
)

func TestInstallerCommandLine(t *testing.T) {
	path := `C:\Users\John Doe\AppData\Local\Temp\Like4LikesTool-update\Like4LikesTool-setup-0.2.0.exe`
	dir := `C:\Users\John Doe\AppData\Local\Programs\Like4LikesTool\`
	want := `"C:\Users\John Doe\AppData\Local\Temp\Like4LikesTool-update\Like4LikesTool-setup-0.2.0.exe" /S /D=C:\Users\John Doe\AppData\Local\Programs\Like4LikesTool`
	if got := installerCmdLine(path, dir); got != want {
		t.Fatalf("command line\n got %s\nwant %s", got, want)
	}
	cmd := installerCommand(path, dir)
	a := cmd.SysProcAttr
	if a == nil || a.CmdLine != want {
		t.Fatalf("SysProcAttr = %+v", a)
	}
	if a.CreationFlags&detachedProcess == 0 || a.CreationFlags&createNewProcessGroup == 0 {
		t.Fatalf("installer not detached: flags %#x", a.CreationFlags)
	}
}

func TestRunInstallerNeedsFolder(t *testing.T) {
	if err := RunInstaller(`C:\nowhere\setup.exe`, "  "); err == nil {
		t.Fatal("ran without an install folder")
	}
}
