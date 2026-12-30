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

// denseNames are the names in a script without spaces that are a word as well,
// as wordNames are in English: 建设 is the given name of 刘建设, and a part of the
// word 基础建设. They are replaced where the text shows that a person is meant, and
// any other name in such a script everywhere.
var denseNames = readWords(`
	建设 建設 建国 建國 国庆 國慶 国家 國家 王国 王國 中国 中國 中华 中華 新华 新華 文化 文明 文学 文學 文章 和平 平安 安全 安心 光明 胜利 勝利 自强 自強 自立
	自由 自然 公平 正义 正義 诚信 誠信 未来 未來 希望 幸福 健康 快乐 快樂 吉祥 成功 成长 成長 进步 進步 前进 前進 先锋 先鋒 振兴 振興 发展 發展 开放 開放
	改革 创新 創新 团结 團結 解放 革命 人民 新民 新生 永久 东方 東方 南方 北方 西方 长江 長江 黄河 黃河 泰山 江山 大海 海洋 天空 太阳 太陽 阳光 陽光 月亮
	星星 白云 白雲 春天 春风 春風 明天 清明 中秋 元旦 黄金 黃金 白金 金山 水晶 王子 公主 世界 世纪 世紀 时代 時代 科学 科學 学习 學習 思想 毛利 马力 馬力
	高原 高峰 高山 高中 石油 任何 方向 万一 萬一 周一 白天 许可 許可 江南 清华 清華 百合 玫瑰 雪花
	山口 石川 福島 宮崎 千葉 長野 秋田 福井 富山 岡山 川崎 長崎 香川 徳島 高知 佐賀 熊本 宮城 山形 静岡 広島 奈良 三重 青森 岩手 神戸 京都 東京 大阪 横浜
	仙台 福岡 沖縄 品川 目黒 上野 中野 大宮 日立 五十 平和 勇気 大和 さくら ひかり のぞみ みなみ みらい つばさ こころ ひなた
	지원 수정 시연 하늘 이슬 사랑 나라 보람 슬기 우리 미래 지우 하나 가을 여름 겨울 하루 소리 바다 구름 다운 유리 지혜 은혜 미소 진주 정의 새벽 보배 은하
	세계 수지 인수 상수 기호 기준 영수 영상 용기 보라 현지 현실 진실 연주 연수 태양 세종 경주 주연 성실 승리 영광 평화 통일 나무 아침 수리 가치`)

// koreanFamilies are the family names of two syllables. Every other has one.
var koreanFamilies = readWords("남궁 황보 제갈 사공 선우 서문 독고 동방")

// addressed is how people are spoken to after their name in such a script, and
// afterDense all that can follow it: that, an ending or a word such as の and 的,
// or what somebody's agent is called.
const spokenTo = `さん|ちゃん|様|氏|君|殿|先生|老师|老師|小姐|女士|同学|同學|님|씨`

var (
	addressed  = regexp.MustCompile(spokenTo)
	afterDense = regexp.MustCompile(spokenTo + `|[ぁ-ゖ]|的|之|助手|助理|机器人|機器人|代理|アシスタント|ボット|エージェント|` +
		`의|이|가|은|는|와|과|에게|한테|봇|비서|도우미`)
)

// fileEnds end the names of files that look like an address: logo@2x.png.
var fileEnds = readWords("png jpg jpeg gif svg webp ico bmp css js json html")

// glueStarts are the ones they put before it, as in askdana.
var glueStarts = readWords("ask my hey hi the for by from bot ai app")
