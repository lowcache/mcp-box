//go:build windows

package main

// userArgs leaves user mapping to Docker Desktop on Windows.
func userArgs() []string {
	return nil
}
