//go:build !windows

package vault

// renameBusy: only Windows locks a file that is being renamed over.
func renameBusy(error) bool { return false }
