package vcs

import (
	"fmt"
	"runtime/debug"
	"strconv"
)

func Version() string {
	var (
		revision    string
		modified    bool
		modifiedErr error
	)

	bi, ok := debug.ReadBuildInfo()
	if ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				revision = s.Value
			case "vcs.modified":
				modified, modifiedErr = strconv.ParseBool(s.Value)
			}
		}
	}

	if modified && modifiedErr == nil {
		return fmt.Sprintf("%s_dirty", revision)
	}
	return revision
}
