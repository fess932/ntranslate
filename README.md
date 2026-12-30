# ntranslate

Translates web novels and games (Ren'Py, KiriKiri, Godot 4, JavaScript) from English into Russian with a local
model, keeping names and terms the same from beginning to end.

## Games

```sh
ntranslate "C:\Games\SomeGame-1.0-pc"
```

Or start it with a double click and drop the game's folder into the window.
It starts the model in LM Studio, translates, checks the result and puts it
into the game as an ordinary Ren'Py translation, `game/tl/russian`; the scripts
of the game are not touched. Delete that folder to have the game in English
again. A game that has Russian already is left alone unless given `-force`.

How it works:

- The game's own engine lists the text (`renpy/helper.rpy` is put into the game
  for the seconds this takes), so archives and compiled scripts just work.
- Another version of the game nearby that is in Russian is found by itself (or
  named with `-from`). Its lines are matched by the statements around them and
  reused, so an update costs only its new lines.
- Dialogue goes in batches of 20 lines (`-batch`) with who says each, the lines
  around, the cast with genders, the glossary, and the most similar lines
  translated before.
- Each answer repeats the first words of the line it translates. If they are of
  another line, the batch has slid and the answer is thrown away.
- Every line is checked: `[variables]`, `{tags}` and line breaks intact, no
  English or Chinese left, no loops, refusals or remarks, names as in the
  glossary, the speaker's own gender, numbers, length. What fails is asked for
  again in small parts, with the reason; a line that still would break the
  game stays in English.
- At the end the engine loads the translated game and checks every line and
  tag. If it refuses, the game is put back as it was.

`ntranslate` in the game's folder keeps the work: `memory.json` (every line; a
stopped run goes on from here), `cast.json` and `glossary.json` (to correct by
hand; then delete the lines concerned from `memory.json` and run again), and
`report.json` (what stayed in English and what looks doubtful).

`-limit 200` tries a model on some lines, `-model` chooses another one, `-font`
gives a font to use where the game's have no Russian letters.

In `cast.json` the entry with an empty key is the narrator: give it a gender if
the story is told by one of the characters. An entry such as `"@02_*"` is the
narrator of the script files with such names.

### Other engines

- KiriKiri 2 and Z: the translation is put next to the game as one more
  `patch*.xp3`; delete that file to undo. Games in Japanese only and encrypted
  archives are refused. The engine may not start from a folder with Japanese
  letters in its path.
- Godot 4 (give the `.exe` or `.pck`): the text comes from the data files, scripts
  and scenes in the archive. The game is not changed: `override.cfg` next to it
  loads a script with the translation; delete that file to undo. Encrypted games
  are not read. New: the whole path has not been run on a finished game yet.
- JavaScript, alone or in Electron: strings are replaced in the scripts, the
  originals are kept in `ntranslate/original`. `ntranslate/variables.json`, such
  as `{"{anna}": "Anna"}`, writes a name in place of a variable so that it can be
  declined.

## Novels

Novels are translated from English or Chinese, chapter by chapter, keeping names and terms the same across thousands of
chapters. The language is told from the text: a chapter written mostly in
Chinese characters gets prompts for Chinese (names in the Palladius system,
cultivation terms by meaning), its new names are found by the model since
Chinese has no capital letters, and the glossary matches names without spaces
around them. The glossary's `"en"` field then holds the Chinese form.
Downloading is [novelkit](https://github.com/fess932/novelkit)'s job; this
module only translates.

- `llm` — any OpenAI-compatible API (LM Studio, Ollama, llama.cpp server, vLLM).
  Thinking is off by default: about 4x faster for a small loss in quality.
- `glossary` — names and terms with their translations; the entries found in a
  chapter go into its prompt, and the translation is checked against them
  whatever the case ending. Before each chapter the capitalised names it
  mentions that the glossary lacks are given Russian forms by the model and
  added, so they read the same from then on.
- `check` — mechanical faults: lost or merged paragraphs, English left
  untranslated, CJK characters, glossary misses, dangling dashes, suspicious
  length, English or unbalanced quotation marks.
- `typo` — Russian typography whatever the model returned: a line of dialogue
  opens with an em dash, quotes are «ёлочки», no stray quotation marks.
- `translate` — splits a chapter into pieces, translates, checks, and retries
  with the problems listed until the piece passes or attempts run out; a missed
  glossary term alone is kept, and a lost paragraph count or an answer cut off
  at the limit splits the piece in halves at once.

```sh
go install github.com/fess932/ntranslate/cmd/ntranslate@latest
ntranslate -out out/book -from 1 -to 5 https://freewebnovel.com/novel/<book>
```

`out/book/glossary.json` is read before translating and grows as it goes; an
entry can be corrected by hand, and `"locked": true` marks one a person chose:

```json
{"entries": [
  {"en": "Felix Ariel", "ru": "Феликс Ариэль", "kind": "character", "note": "protagonist, male"}
]}
```

Tested with `gemma-4-12b-it` (Q6_K) on an RTX 4080: about 2 minutes for a
chapter of 100 paragraphs.
