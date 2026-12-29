// Command ntranslate translates web novels and Ren'Py games into Russian with
// a local model.
//
//	ntranslate -from 1 -to 1 https://freewebnovel.com/novel/<book>
//	ntranslate C:\Games\SomeGame-1.0-pc
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/fess932/novelkit/novel"
	"github.com/fess932/novelkit/sources/freewebnovel"
	"github.com/fess932/novelkit/sources/ranobelib"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/translate"
)

func main() {
	args := os.Args[1:]
	clicked := len(args) == 0
	if clicked {
		args = []string{askForGame()}
	}
	var err error
	if isGame(args[0]) {
		err = runGame(args)
	} else if clicked {
		err = fmt.Errorf("no such folder: %s", args[0])
	} else {
		err = run()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ntranslate:", err)
	}
	if clicked || (len(args) == 1 && isGame(args[0])) {
		waitForEnter()
	}
	if err != nil {
		os.Exit(1)
	}
}

func run() error {
	from := flag.Int("from", 1, "first chapter, counted from 1")
	to := flag.Int("to", 0, "last chapter; 0 means the same as -from")
	out := flag.String("out", "out", "directory for the chapters, glossary.json is read from it")
	api := flag.String("llm", "http://127.0.0.1:1234/v1", "OpenAI-compatible API")
	model := flag.String("model", "gemma-4-12b-it", "model name")
	think := flag.Bool("think", false, "let the model think before answering (about 4x slower)")
	review := flag.Bool("review", false, "second pass: the model checks its own translation")
	showBrowser := flag.Bool("show-browser", false, "open a browser window, to pass a Cloudflare check by hand")
	checkGlossary := flag.String("check-glossary", "", "give every unchecked entry of this glossary.json its second look, then exit")
	flag.Parse()
	if *checkGlossary != "" {
		return checkWholeGlossary(*checkGlossary, *api, *model)
	}
	if flag.NArg() != 1 {
		return errors.New("usage: ntranslate [flags] <link to a book or chapter>")
	}
	if *to == 0 {
		*to = *from
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	fwn := freewebnovel.NewSource(freewebnovel.WithVisibleBrowser(*showBrowser),
		freewebnovel.WithNotifier(func(n freewebnovel.Notice) { fmt.Fprintf(os.Stderr, "  … %+v\n", n) }))
	defer fwn.Close()
	var reg novel.Registry
	reg.Register(fwn)
	reg.Register(ranobelib.NewSource())

	link := flag.Arg(0)
	src, bookID, err := reg.Resolve(link)
	if err != nil {
		return err
	}
	book, err := src.Book(ctx, bookID)
	if err != nil {
		return fmt.Errorf("book: %w", err)
	}
	edition := ""
	if len(book.Editions) > 0 {
		edition = book.Editions[0].ID
	}
	chapters, err := src.Chapters(ctx, bookID, edition)
	if err != nil {
		return fmt.Errorf("chapter list: %w", err)
	}
	fmt.Printf("%s: %d chapters\n", book.Title, len(chapters))
	if *from < 1 || *to > len(chapters) || *from > *to {
		return fmt.Errorf("chapters %d..%d are outside 1..%d", *from, *to, len(chapters))
	}

	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	g, err := glossary.Load(filepath.Join(*out, "glossary.json"))
	if err != nil {
		return fmt.Errorf("glossary: %w", err)
	}
	client := llm.NewClient(*api, *model)
	client.Think = *think
	tr := translate.New(client)
	tr.Review = *review
	tr.Log = func(format string, args ...any) { fmt.Printf("  "+format+"\n", args...) }

	for _, ci := range chapters[*from-1 : *to] {
		ch, err := src.Chapter(ctx, bookID, edition, ci)
		if err != nil {
			return fmt.Errorf("chapter %d: %w", ci.Index, err)
		}
		paragraphs := splitParagraphs(ch.Content.PlainText())
		title := ci.Title()
		fmt.Printf("%s: %d paragraphs\n", title, len(paragraphs))
		base := filepath.Join(*out, fmt.Sprintf("%05d", ci.Index))
		if err := os.WriteFile(base+".en.txt", []byte(title+"\n\n"+strings.Join(paragraphs, "\n\n")+"\n"), 0o644); err != nil {
			return err
		}
		start := time.Now()
		if changed, err := tr.Terms(ctx, paragraphs, g); err != nil {
			return fmt.Errorf("%s: %w", title, err)
		} else if changed {
			if err := g.Save(filepath.Join(*out, "glossary.json")); err != nil {
				return err
			}
		}
		res, err := tr.Translate(ctx, translate.Chapter{Paragraphs: append([]string{title}, paragraphs...), Glossary: g})
		if err != nil {
			return fmt.Errorf("%s: %w", title, err)
		}
		if err := os.WriteFile(base+".ru.txt", []byte(strings.Join(res.Paragraphs, "\n\n")+"\n"), 0o644); err != nil {
			return err
		}
		fmt.Printf("  done in %s, %d calls, %d tokens out, %d problems left\n",
			time.Since(start).Round(time.Second), res.Calls, res.Usage.Completion, len(res.Problems))
		for _, p := range res.Problems {
			fmt.Printf("  ! %s\n", p)
		}
	}
	return nil
}

func splitParagraphs(text string) []string {
	var out []string
	for _, p := range strings.Split(text, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func checkWholeGlossary(path, api, model string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	g, err := glossary.Load(path)
	if err != nil {
		return err
	}
	tr := translate.New(llm.NewClient(api, model))
	tr.Log = func(format string, args ...any) { fmt.Printf("  "+format+"\n", args...) }
	looked, err := tr.CheckGlossary(ctx, g)
	fmt.Printf("looked at %d entries, %d left\n", looked, len(g.Entries))
	if looked > 0 {
		if serr := g.Save(path); serr != nil {
			return serr
		}
	}
	return err
}
