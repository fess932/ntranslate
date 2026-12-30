package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/fess932/ntranslate/game"
	"github.com/fess932/ntranslate/llm"
)

// gameModel is the model games are translated with: one that does not refuse
// or soften adult scenes.
const gameModel = "qwen3.8-9b-distill-uncensored-heretic-i1"

type list []string

func (l *list) String() string     { return strings.Join(*l, ", ") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

func isGame(path string) bool {
	st, err := os.Stat(path)
	return err == nil && (st.IsDir() || strings.EqualFold(filepath.Ext(path), ".exe") || strings.EqualFold(filepath.Ext(path), ".pck"))
}

// askForGame is for a program started with a double click.
func askForGame() string {
	fmt.Print("Папка с игрой или её exe (можно перетащить сюда): ")
	s, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.Trim(strings.TrimSpace(s), `"'`)
}

// waitForEnter keeps the window of a program started with a double click, or
// by dropping a folder on it, open until its result is read.
func waitForEnter() {
	if st, err := os.Stdin.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return
	}
	fmt.Print("\nEnter — закрыть.")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func runGame(args []string) error {
	fs := flag.NewFlagSet("ntranslate <game folder>", flag.ExitOnError)
	api := fs.String("llm", "http://127.0.0.1:1234/v1", "OpenAI-compatible API")
	model := fs.String("model", gameModel, "model name")
	var from list
	fs.Var(&from, "from", "folder of a Russian version of the same game to reuse; may be repeated. Found by itself when it lies nearby")
	alone := fs.Bool("alone", false, "do not look for other versions of the game nearby")
	force := fs.Bool("force", false, "translate even if the game has Russian already")
	limit := fs.Int("limit", 0, "stop after about this many lines, to try a model")
	workers := fs.Int("workers", 4, "requests at once")
	lines := fs.Int("batch", 20, "lines in one request, at most 99")
	font := fs.String("font", "", "font file to use where the game's fonts have no Russian letters")
	dir := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	found := game.Find(dir)
	if len(found) == 0 {
		return fmt.Errorf("%w: %s", game.ErrNotGame, dir)
	}
	client := llm.NewClient(*api, *model)
	var failed []error
	for _, g := range found {
		if len(found) > 1 {
			fmt.Printf("\n== %s\n", filepath.Base(g))
		}
		theirs := from
		if !*alone && len(theirs) == 0 {
			theirs = game.Related(g)
		}
		if err := translateGame(ctx, g, game.Options{
			Model: &lazy{Client: client, workers: *workers}, From: theirs, Force: *force, Limit: *limit, Workers: *workers,
			BatchLines: *lines, Attempts: 3, Font: *font,
			Log: func(format string, a ...any) { fmt.Printf(format+"\n", a...) },
		}); err != nil {
			if len(found) == 1 || ctx.Err() != nil {
				return err
			}
			fmt.Println("Skipped:", err)
			failed = append(failed, fmt.Errorf("%s: %w", filepath.Base(g), err))
		}
	}
	if len(failed) == len(found) {
		return errors.Join(failed...)
	}
	return nil
}

func translateGame(ctx context.Context, dir string, o game.Options) error {
	rep, err := game.Translate(ctx, dir, o)
	if err != nil {
		return err
	}
	fmt.Printf("\nDone in %s: %d lines reused, %d translated, %d left in English, %d worth a look.\n",
		rep.Took.Round(time.Second), rep.Reused, rep.Translated, len(rep.Left), len(rep.Doubtful))
	if v := rep.Verdict; v != nil {
		fmt.Printf("The game's engine loads it: %d dialogue blocks, %d without a translation, %d strings, %d broken tags.\n",
			v.Total, v.Missing, v.Strings, len(v.Bad))
	}
	for _, n := range rep.Notes {
		fmt.Println(n)
	}
	if len(rep.Fonts) > 0 {
		fmt.Printf("Fonts without Russian letters, replaced: %s\n", strings.Join(rep.Fonts, ", "))
	}
	fmt.Println("Start the game as usual, it is in Russian. Details: report.json in the folder ntranslate next to it.")
	return nil
}
