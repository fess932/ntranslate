package renpy

import (
	_ "embed"
	"regexp"
	"strings"
)

// engine_ru.rpy is Ren'Py's own Russian translation of its messages and default
// screens (common.rpy and screens.rpy of launcher/game/tl/russian, MIT licence).
//
//go:embed engine_ru.rpy
var engineRU string

var oldNew = regexp.MustCompile(`(?m)^\s*old "((?:[^"\\]|\\.)*)"\s*\n\s*new "((?:[^"\\]|\\.)*)"`)

func engineRussian() map[string]string {
	out := map[string]string{}
	un := strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n", `\t`, "\t")
	for _, m := range oldNew.FindAllStringSubmatch(strings.ReplaceAll(engineRU, "\r\n", "\n"), -1) {
		if m[2] != "" {
			out[un.Replace(m[1])] = un.Replace(m[2])
		}
	}
	return out
}
