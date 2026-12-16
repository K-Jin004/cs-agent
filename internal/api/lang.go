package api

import (
	"strings"
	"unicode"
)

// replyLanguage guesses the language of a customer message, so the draft can be told explicitly which
// language to write in. With an English system prompt and English reference documents, small models
// otherwise tend to answer in English whatever the customer wrote. Returns "" when the guess is English
// or unclear (no extra instruction is added then).
func replyLanguage(msg string) string {
	var han, kana, hangul, cyr, arabic, letters int
	for _, r := range msg {
		switch {
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			kana++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.Is(unicode.Hangul, r):
			hangul++
		case unicode.Is(unicode.Cyrillic, r):
			cyr++
		case unicode.Is(unicode.Arabic, r):
			arabic++
		}
		if unicode.IsLetter(r) {
			letters++
		}
	}
	switch {
	case kana >= 2:
		return "Japanese"
	case han >= 2 && han*4 >= letters:
		return "Chinese"
	case hangul >= 2:
		return "Korean"
	case cyr >= 3:
		return "Russian"
	case arabic >= 3:
		return "Arabic"
	}
	// Latin-script languages: count common function words.
	words := strings.FieldsFunc(strings.ToLower(msg), func(r rune) bool { return !unicode.IsLetter(r) })
	best, bestN, enN := "", 0, 0
	for _, w := range words {
		if latinWords["English"][w] {
			enN++
		}
	}
	for _, lang := range []string{"Spanish", "Portuguese", "French", "German", "Italian"} {
		n := 0
		for _, w := range words {
			if latinWords[lang][w] {
				n++
			}
		}
		if n > bestN {
			best, bestN = lang, n
		}
	}
	if bestN >= 2 && bestN > enN {
		return best
	}
	return ""
}

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// Words that are frequent in one language and rare in the others (accented forms help tell them apart).
var latinWords = map[string]map[string]bool{
	"English":    wordSet("the and is are you your we our what how can do does please price for with of to"),
	"Spanish":    wordSet("el la los las es son usted su sus qué cuál cuánto cómo para por con del hola gracias precio presión también pero muy necesitamos quiero tienen puede"),
	"Portuguese": wordSet("o os as é são você seu sua qual quanto como para com do da não obrigado olá preço também mas muito precisamos quero têm pode vocês"),
	"French":     wordSet("le la les est sont vous votre vos quel quelle combien comment pour avec du des bonjour merci prix aussi mais très nous avons voulons pouvez"),
	"German":     wordSet("der die das ist sind sie ihr ihre ihres wie was welche für mit und nicht guten tag danke preis auch aber sehr wir brauchen können haben"),
	"Italian":    wordSet("il lo gli è sono lei suo sua quale quanto come per con del della buongiorno grazie prezzo anche ma molto abbiamo vogliamo potete"),
}

// languageNote is appended after the customer message when the reply should not be in English.
func languageNote(msg string) string {
	lang := replyLanguage(msg)
	if lang == "" {
		return ""
	}
	return "\n\n(Write the whole reply in " + lang + ", the language of this customer message. Only the text inside [Rep to confirm: ...] placeholders stays in English.)"
}
