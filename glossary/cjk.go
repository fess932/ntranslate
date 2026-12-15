package glossary

import "unicode"

// IsCJK reports a Chinese, Japanese or Korean character. Such text puts no
// spaces between words, so a name may begin or end at any character.
func IsCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// Chinese reports whether text is written mostly in Chinese characters, one
// of them weighing as much as three letters of a Latin word.
func Chinese(text string) bool {
	han, other := 0, 0
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.IsLetter(r):
			other++
		}
	}
	return han > 0 && han*3 > other
}
