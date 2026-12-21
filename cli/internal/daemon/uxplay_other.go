//go:build !windows

package daemon

import "os"

func readShared(name string) ([]byte, error) { return os.ReadFile(name) }

// uxplayRunning: not tracked off Windows, so the daemon starts UxPlay whenever it finds no frames coming.
func uxplayRunning(exe string) uint32 { return 0 }
