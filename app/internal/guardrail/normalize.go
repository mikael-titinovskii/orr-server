package guardrail

import "strings"

// invisible is the set a reader cannot see: U+200B zero-width space, U+200C and
// U+200D non-joiner and joiner, U+2060 word joiner, and U+FEFF the byte-order
// mark.
var invisible = strings.NewReplacer(
	"\u200b", "",
	"\u200c", "",
	"\u200d", "",
	"\u2060", "",
	"\ufeff", "",
)

// stripInvisibles removes those characters before a rule sees the text. Rules
// judge what the reader sees: an attacker who splits a trigger word with a
// zero-width space must not slip past a pattern that would match the rendered
// word, and the zero-width space an editor or a web page inserts after a heading
// must not trip a rule on its own.
func stripInvisibles(text string) string { return invisible.Replace(text) }
