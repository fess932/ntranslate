package translate

import "runtime/debug"

const modulePath = "github.com/fess932/ntranslate"

// Version names the ntranslate that is running, as the build recorded it: a
// tag such as v0.9.1 when it is a dependency, the commit when it is built from
// its own tree, "" when the build kept no record.
func Version() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, d := range bi.Deps {
		if d.Path == modulePath {
			if d.Replace != nil {
				return d.Replace.Version
			}
			return d.Version
		}
	}
	if bi.Main.Path != modulePath {
		return ""
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return s.Value[:7]
		}
	}
	return ""
}
