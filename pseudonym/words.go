package pseudonym

import (
	_ "embed"
	"strings"
)

//go:embed words.txt
var wordsText string

//go:embed wordnames.txt
var wordNamesText string

var (
	// ordinaryWords are never a name on their own: see words.txt. A stand-in in
	// the middle of a sentence everybody knows would give itself away, and a team
	// whose address is support@ would take the word support out of the report.
	ordinaryWords = readWords(wordsText)
	// wordNames are the ordinary words that are a person's name as well. They
	// are replaced where the text shows a person is meant: in "Grant's notes",
	// in a whole name such as "Will Page", and on what belongs to that person.
	wordNames = readWords(wordNamesText)
)

func readWords(text string) map[string]bool {
	set := map[string]bool{}
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		for _, w := range strings.Fields(line) {
			set[w] = true
		}
	}
	return set
}

// glueEnds are the short words people stick to a name, as in leebot. A longer
// ordinary word needs no list.
var glueEnds = readWords("bot bots gpt ai llm app dev test mcp pc mac")

// glueStarts are the ones they put before it, as in askdana.
var glueStarts = readWords("ask my hey hi the for by from bot ai app")
