//go:build !windows

package main

import (
	"fmt"
	"os"
)

func userArgs() []string {
	return []string{"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())}
}
