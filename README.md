# ntranslate

Translates web novels from English or Chinese into Russian with a local model,
chapter by chapter, keeping names and terms the same across thousands of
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
