package renpy

import (
	"os"
	"path/filepath"
	"sort"
)

// Related finds other versions of the game around dir: folders up to three
// levels below its parent, or two below the folder above, that hold a Ren'Py
// game with the same start script. Newest first.
func Related(dir string) []string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}
	scripts, _ := filepath.Glob(filepath.Join(dir, "*.py"))
	if len(scripts) == 0 {
		return nil
	}
	name := filepath.Base(scripts[0])
	found := map[string]int64{}
	var look func(at string, depth int)
	look = func(at string, depth int) {
		if at == dir {
			return
		}
		if st, err := os.Stat(filepath.Join(at, name)); err == nil {
			if g, err := os.Stat(filepath.Join(at, "game")); err == nil && g.IsDir() {
				found[at] = st.ModTime().Unix()
				if s, err := os.Stat(filepath.Join(at, "game", "script_version.txt")); err == nil {
					found[at] = s.ModTime().Unix()
				}
				return
			}
		}
		if depth == 0 {
			return
		}
		entries, err := os.ReadDir(at)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				look(filepath.Join(at, e.Name()), depth-1)
			}
		}
	}
	parent := filepath.Dir(dir)
	look(parent, 3)
	if up := filepath.Dir(parent); up != parent {
		look(up, 2)
	}
	out := make([]string, 0, len(found))
	for p := range found {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if found[out[i]] != found[out[j]] {
			return found[out[i]] > found[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}
