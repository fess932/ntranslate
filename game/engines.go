package game

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// engine reads the text of one kind of game and puts the translation back.
type engine interface {
	// read lists the text; scenes in the order they are read by the player.
	read(ctx context.Context) (*Game, error)
	// write puts the translation where the game finds it and checks that the
	// game still works, or leaves the game as it was.
	write(ctx context.Context, t *job, scenes [][]unit, ui []unit) error
	// ours tells whether the Russian in the game was put there by write.
	ours() bool
	// work is the folder for what is kept between runs.
	work() string
}

// ErrNotGame means there is no game of a known kind at a path.
var ErrNotGame = errors.New("no Ren'Py, Godot, KiriKiri or JavaScript game here")

func open(path string) (engine, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		if g, err := openGodot(path); g != nil || err != nil {
			return g, err
		}
		return nil, fmt.Errorf("%w: %s", ErrNotGame, path)
	}
	if st, err := os.Stat(filepath.Join(path, "game")); err == nil && st.IsDir() {
		if _, err := os.Stat(filepath.Join(path, "renpy")); err == nil {
			return renpyGame(path), nil
		}
	}
	if k := openKiri(path); k != nil {
		return k, nil
	}
	if w := openWeb(path); w != nil {
		return w, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrNotGame, path)
}

// Find lists the games at path: a folder of a game, a game in one file, or a
// folder with several of either.
func Find(path string) []string {
	if _, err := open(path); err == nil {
		return []string{path}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		p := filepath.Join(path, e.Name())
		if !e.IsDir() && !strings.EqualFold(filepath.Ext(p), ".exe") && !strings.EqualFold(filepath.Ext(p), ".pck") {
			continue
		}
		if _, err := open(p); err == nil || errors.Is(err, errEncrypted) {
			out = append(out, p)
		}
	}
	return out
}

type renpyGame string

func (g renpyGame) read(ctx context.Context) (*Game, error) { return Extract(ctx, string(g)) }
func (g renpyGame) ours() bool                              { return isOurs(string(g)) }
func (g renpyGame) work() string                            { return filepath.Join(string(g), "ntranslate") }
func (g renpyGame) write(ctx context.Context, t *job, scenes [][]unit, ui []unit) error {
	return t.install(ctx, scenes, ui)
}

var (
	code     = regexp.MustCompile(`\{[^{}]*\}|\[[^\[\]]*\]|<[^<>]*>|%[.\d]*[sdf]\b`)
	fileName = regexp.MustCompile(`(?i)\.(?:png|jpe?g|webp|avif|gif|svg|webm|mp4|mkv|avi|ogv|ogg|opus|mp3|m4a|mid|wav|flac|ttf|otf|js|css|html|json|txt|gd|tscn|tres|import)\W*$|^\w+://|^\.{0,2}/|^\w+/\S*$`)
	notText  = regexp.MustCompile(`^[\s\W\d_]*$|^#|[\\/]\w|\w\.\w|\w_\w|==|=>|->|^\w+\(|^[a-z][\w-]*$|&&|\|\|`)
	phrase   = regexp.MustCompile(`[A-Za-z][A-Za-z'’]+`)
	oneWord  = regexp.MustCompile(`^[A-Z](?:[a-z'’-]{2,}|[A-Z]{2,})[.!?:…]*$|^(?:OK|No|On|Go|Up|NO|ON|GO)[.!?:]*$`)
)

// readsAsText tells whether a string of a program is meant for the player: a
// phrase, or a word with a capital letter.
func readsAsText(s string) bool {
	bare := strings.TrimSpace(code.ReplaceAllString(s, " "))
	words := phrase.FindAllString(bare, -1)
	if fileName.MatchString(strings.TrimSpace(s)) || cyrillic(s) {
		return false
	}
	if notText.MatchString(bare) && (len(words) < 5 || strings.Contains(bare, "==")) {
		return false
	}
	if len(words) < 2 {
		return oneWord.MatchString(bare)
	}
	capital := false
	for _, w := range words {
		capital = capital || w[0] >= 'A' && w[0] <= 'Z'
	}
	return capital || strings.ContainsAny(bare[len(bare)-1:], ".!?:") || strings.HasSuffix(bare, "…")
}
