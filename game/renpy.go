// Package game translates games: the text is read out of the game, a local
// model translates it scene by scene with similar lines translated before as
// examples, every line is checked, and the result is put where the game finds
// it, with the original kept.
package game

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed helper.rpy
var helper []byte

const helperName = "zz_ntranslate_helper"

// Line is one say statement (or a statement next to it that is kept as is,
// such as a voice line, when What is nil).
type Line struct {
	Code string  `json:"code"`
	What *string `json:"what"`
	Who  string  `json:"who"`
	Name string  `json:"name"`
}

// Item is a translatable block, or an anchor: a statement without dialogue
// that shows where in the script the blocks around it are.
type Item struct {
	ID      string   `json:"id"`
	Num     int      `json:"line"`
	Lines   []Line   `json:"lines"`
	Anchor  string   `json:"anchor"`
	Choices []string `json:"choices"`
	// Russian is what the game itself already has for Lines, when it does.
	Russian []*string `json:"russian"`
}

// File is one script of the game.
type File struct {
	Name  string `json:"name"`
	Items []Item `json:"items"`
}

// String is text shown outside dialogue: a choice, a name, a button.
type String struct {
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	File   string `json:"file"`
	Num    int    `json:"line"`
	Common bool   `json:"common"`
	// Var is the script variable of a character whose name this is.
	Var     string `json:"var"`
	Russian string `json:"russian"`
}

// Font is a font file of the game.
type Font struct {
	Name string `json:"name"`
	Copy string `json:"copy"`
	Data []byte `json:"-"`
}

// Game is everything there is to translate.
type Game struct {
	Dir       string   `json:"-"`
	Title     string   `json:"title"`
	Engine    string   `json:"renpy"`
	Files     []File   `json:"files"`
	Strings   []String `json:"strings"`
	Fonts     []Font   `json:"fonts"`
	Languages []string `json:"languages"`
	// Known are lines the game itself has in Russian.
	Known []Record `json:"-"`
}

// Extract reads the text of the game in dir by running its own engine, so
// archives and compiled scripts need no unpacking.
func Extract(ctx context.Context, dir string) (*Game, error) {
	out, err := os.MkdirTemp("", "ntranslate-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(out)
	if err := runEngine(ctx, dir, "ntranslate_extract", out, ""); err != nil {
		return nil, err
	}
	g := &Game{Dir: dir}
	if err := readJSON(filepath.Join(out, "game.json"), g); err != nil {
		return nil, fmt.Errorf("renpy: the engine did not list the text: %w", err)
	}
	for i := range g.Fonts {
		if g.Fonts[i].Data, err = os.ReadFile(filepath.Join(out, filepath.Base(g.Fonts[i].Copy))); err != nil {
			return nil, err
		}
	}
	return g, nil
}

// Verdict is what the engine says about a finished translation.
type Verdict struct {
	Total   int `json:"total"`
	Missing int `json:"missing"`
	Strings int `json:"strings"`
	Bad     []struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	} `json:"bad"`
}

// Verify loads the translated game in its own engine: that every file parses,
// every line is found and every text tag is one the engine accepts.
func Verify(ctx context.Context, dir, lang string) (*Verdict, error) {
	out, err := os.MkdirTemp("", "ntranslate-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(out)
	if err := runEngine(ctx, dir, "ntranslate_verify", out, lang); err != nil {
		return nil, err
	}
	v := &Verdict{}
	return v, readJSON(filepath.Join(out, "verify.json"), v)
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func runEngine(ctx context.Context, dir, command, out, lang string) error {
	python, script, err := findEngine(dir)
	if err != nil {
		return err
	}
	game := filepath.Join(dir, "game")
	remove := func() {
		for _, ext := range []string{".rpy", ".rpyc"} {
			_ = os.Remove(filepath.Join(game, helperName+ext))
		}
	}
	remove()
	defer remove()
	if err := os.WriteFile(filepath.Join(game, helperName+".rpy"), helper, 0o644); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, script, dir, command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NTRANSLATE_OUT="+out, "NTRANSLATE_LANG="+lang,
		"SDL_VIDEODRIVER=dummy", "SDL_AUDIODRIVER=dummy", "RENPY_SIMPLE_EXCEPTIONS=1")
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	started := time.Now()
	err = cmd.Run()
	for _, name := range []string{"errors.txt", "traceback.txt"} {
		p := filepath.Join(dir, name)
		if st, serr := os.Stat(p); serr == nil && st.ModTime().After(started.Add(-time.Second)) {
			raw, _ := os.ReadFile(p)
			_ = os.Remove(p)
			return fmt.Errorf("renpy: the engine reports:\n%.2000s", raw)
		}
	}
	if err != nil {
		return fmt.Errorf("renpy: %s: %w\n%.2000s", command, err, log.String())
	}
	return nil
}

// findEngine returns the game's bundled Python and its start script.
func findEngine(dir string) (python, script string, err error) {
	if st, e := os.Stat(filepath.Join(dir, "game")); e != nil || !st.IsDir() {
		return "", "", fmt.Errorf("renpy: %s is not a Ren'Py game: it has no game folder", dir)
	}
	exe, system := "python", "linux"
	switch runtime.GOOS {
	case "windows":
		exe, system = "python.exe", "windows"
	case "darwin":
		system = "mac"
	}
	found, _ := filepath.Glob(filepath.Join(dir, "lib", "*"+system+"*", exe))
	for _, p := range found {
		if python == "" || strings.Contains(p, "x86_64") {
			python = p
		}
	}
	if python == "" {
		return "", "", errors.New("renpy: the game has no engine for this system in lib")
	}
	scripts, _ := filepath.Glob(filepath.Join(dir, "*.py"))
	if len(scripts) == 0 {
		return "", "", errors.New("renpy: the game has no start script (*.py)")
	}
	return python, scripts[0], nil
}
