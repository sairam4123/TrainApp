// Package bin finds this module's other commands, for the apps that run
// them.
package bin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Find finds one of the commands: in dir if set, else next to this one, in
// dist/ or on $PATH. hint says how to build it. On Windows it looks for
// name.exe.
func Find(name, dir, hint string) (string, error) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if dir != "" {
		p := filepath.Join(dir, name)
		if !IsFile(p) {
			return "", fmt.Errorf("no %s in %s", name, dir)
		}
		return p, nil
	}
	var tried []string
	if exe, err := os.Executable(); err == nil {
		tried = append(tried, filepath.Dir(exe))
	}
	tried = append(tried, "dist")
	for _, d := range tried {
		if p := filepath.Join(d, name); IsFile(p) {
			return filepath.Abs(p)
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("no %s next to this command, in dist/ or on $PATH: %s", name, hint)
}

// IsFile reports whether p is a regular file.
func IsFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
