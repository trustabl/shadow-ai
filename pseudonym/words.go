package pseudonym

import (
	_ "embed"
	"regexp"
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

// afterDense is what follows a name in a script without spaces: an ending or a
// word such as の and 的, how people are addressed, or what somebody's agent is
// called.
var afterDense = regexp.MustCompile(`[ぁ-ゖ]|的|之|様|氏|君|殿|先生|老师|老師|小姐|女士|同学|助手|助理|机器人|機器人|代理|アシスタント|ボット|エージェント|` +
	`님|씨|의|이|가|은|는|와|과|에게|한테|봇|비서|도우미`)

// fileEnds end the names of files that look like an address: logo@2x.png.
var fileEnds = readWords("png jpg jpeg gif svg webp ico bmp css js json html")

// glueStarts are the ones they put before it, as in askdana.
var glueStarts = readWords("ask my hey hi the for by from bot ai app")
