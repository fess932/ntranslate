package translate

import (
	_ "embed"
	"strings"

	"github.com/fess932/ntranslate/glossary"
)

//go:embed prompts/translate_zh.txt
var translateZhPrompt string

//go:embed prompts/terms_zh.txt
var termsZhPrompt string

var toChinese = strings.NewReplacer(
	"an English web novel", "a Chinese web novel",
	"its English original", "its Chinese original",
	"the entry's English exactly", "the entry's Chinese exactly",
)

const chineseNote = "\n\nThe book is Chinese, so the source forms are Chinese. Names of people and places follow the Palladius system, syllable by syllable (林动 = Линь Дун, 青阳镇 = посёлок Цинъян), and are never translated by their meaning. A form of address on its own (师父, 师兄, 前辈) is not a name.\n"

// prompt is base as it reads for the language of text: the prompts are written
// for English novels, and a Chinese one gets them retold for Chinese.
func prompt(base, text string) string {
	if !glossary.Chinese(text) {
		return base
	}
	return toChinese.Replace(base) + chineseNote
}
