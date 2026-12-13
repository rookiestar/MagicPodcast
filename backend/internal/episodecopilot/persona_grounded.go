package episodecopilot

import (
	"regexp"
	"strconv"
	"strings"

	"magicpodcast/internal/contentsearch"
)

// Deterministic stance verification for prepared conclusions. A quotation
// only grounds a conclusion when the conclusion's polarity matches the
// utterance around the quotation and truncation has not flipped the meaning.
// It runs before anything reaches the reader: a rejected conclusion falls
// back to the regular answer flow instead of being published and retracted.

const stanceCoreMinRunes = 2

// Full-answer sentences are longer paraphrases, so they must share a longer
// verbatim span with the cited utterance before polarity is compared.
const stanceSentenceMinRunes = 6

// Low-ambiguity negation morphemes only: 无/非/未/别/休 also appear inside
// ordinary words (无限制, 非常, 未来, 别人, 休息) and would corrupt parity.
var stanceNegationMarkers = "不没莫勿"

var stanceClauseDelimiters = "。！？；，,、\n：:！?"

var stanceSentenceDelimiters = "。！？\n；"

var stanceRhetoricalMarkers = []string{"难道", "岂", "怎么能", "怎能", "怎么可以", "岂能"}

var stanceQuestionReportMarkers = []string{"难道", "岂", "反问", "质问", "疑问", "能否", "是否", "吗", "呢", "怎么", "为什么"}

var stanceConditionalMarkers = []string{"如果", "假如", "要是", "只要", "只有", "除非", "一旦", "万一", "倘若", "若"}

var stanceConditionalKeep = []string{"如果", "假如", "要是", "只要", "只有", "除非", "一旦", "万一", "倘若", "才", "若"}

var stanceSpeechVerbs = []string{"说", "讲", "问道", "问", "答道", "答", "喊", "称", "表示", "提到", "谈到", "写道", "转述", "念", "追问", "反问", "解释"}

var stanceOtherSpeaker = []string{"主持人", "嘉宾", "来宾", "对方", "大家", "他", "她", "它"}

var stanceTimeQualifiers = []string{"几年前", "几个月前", "年前", "去年", "前年", "上个月", "以前", "当初", "当时", "那时候", "那会儿", "现在", "如今", "目前", "而今", "当下"}

var stanceStanceVerbs = []string{"赞成", "反对", "支持", "同意", "觉得", "认为", "喜欢"}

var stanceSelfReports = []string{"我说", "我讲", "我提", "我答", "我称", "我表示"}

type stanceSpan struct {
	start, end int // rune offsets into the first text
}

func stanceRunes(text string) []rune {
	return []rune(text)
}

// longestSharedSpan returns the longest common run that can carry a stance.
// longestSharedSpan returns the longest common run that can carry a stance.
// The run stops at clause punctuation instead of spanning it, so an anchor
// never binds two clauses together.
func longestSharedSpan(a, b []rune) stanceSpan {
	best := stanceSpan{}
	for i := 0; i < len(a); i++ {
		if strings.ContainsRune(stanceClauseDelimiters, a[i]) {
			continue
		}
		for j := 0; j < len(b); j++ {
			if a[i] != b[j] || strings.ContainsRune(stanceClauseDelimiters, b[j]) {
				continue
			}
			k := 1
			for i+k < len(a) && j+k < len(b) && a[i+k] == b[j+k] &&
				!strings.ContainsRune(stanceClauseDelimiters, a[i+k]) {
				k++
			}
			if k > best.end-best.start {
				best = stanceSpan{i, i + k}
			}
		}
	}
	return best
}

// scanBack collects negation markers and the nearest time qualifier
// immediately before the span, back to the clause boundary. There is no
// rune cap: a long modifier phrase between the stance verb and the span must
// not hide the negation.
func scanBack(text []rune, start int) (negations int, timeMarker string) {
	for pos := start - 1; pos >= 0; pos-- {
		r := text[pos]
		if strings.ContainsRune(stanceClauseDelimiters, r) {
			break
		}
		if strings.ContainsRune(stanceNegationMarkers, r) {
			negations++
			continue
		}
		if timeMarker == "" {
			for _, marker := range stanceTimeQualifiers {
				markerRunes := stanceRunes(marker)
				from := pos + 1 - len(markerRunes)
				if from >= 0 && string(text[from:pos+1]) == marker {
					timeMarker = marker
					break
				}
			}
		}
	}
	return negations, timeMarker
}

func containsAny(text string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func clauseStart(text []rune, start int) int {
	pos := start
	for pos > 0 && !strings.ContainsRune(stanceClauseDelimiters, text[pos-1]) {
		pos--
	}
	return pos
}

func sentenceStart(text []rune, start int) int {
	pos := start
	for pos > 0 && !strings.ContainsRune(stanceSentenceDelimiters, text[pos-1]) {
		pos--
	}
	return pos
}

func sentenceEnd(text []rune, from int) int {
	pos := from
	for pos < len(text) {
		if strings.ContainsRune(stanceSentenceDelimiters, text[pos]) {
			return pos + 1
		}
		pos++
	}
	return len(text)
}

// quoteReportsOthers rejects a quotation lifted from reported speech of
// someone other than the speaker. Self-reports stay allowed.
func quoteReportsOthers(utterance []rune, quoteStart int, quote []rune) bool {
	if quoteStart > 0 {
		switch utterance[quoteStart-1] {
		case '”', '』', '」', '\'':
			return true
		}
	}
	prefix := string(quote)
	if at := strings.IndexAny(prefix, stanceClauseDelimiters); at >= 0 {
		prefix = prefix[:at]
	}
	// The speaker restating their own words ("我说不支持…") is fine.
	if strings.HasPrefix(prefix, "我") && containsAny(prefix, stanceSpeechVerbs) {
		return false
	}
	headRunes := stanceRunes(string(utterance[sentenceStart(utterance, quoteStart):quoteStart]))
	verbAt := -1
	for _, verb := range stanceSpeechVerbs {
		at := indexRunes(headRunes, stanceRunes(verb))
		if at > verbAt {
			verbAt = at
		}
	}
	if verbAt < 0 {
		return false
	}
	// The subject sits just before the verb; a first-person subject means the
	// speaker reported their own words, which stays allowed.
	from := verbAt - 6
	if from < 0 {
		from = 0
	}
	tail := string(headRunes[from:verbAt])
	if strings.Contains(tail, "我") || strings.Contains(tail, "自己") || strings.Contains(tail, "本人") {
		return false
	}
	if containsAny(tail, stanceOtherSpeaker) {
		return true
	}
	// An unverifiable subject is treated as reported speech.
	return true
}

// quoteUnderSentenceCondition rejects stance quotes lifted from the middle of
// a conditional sentence when the conclusion drops the condition.
func quoteUnderSentenceCondition(utterance []rune, quoteStart int) bool {
	sentence := string(utterance[sentenceStart(utterance, quoteStart):quoteStart])
	trimmed := strings.TrimSpace(sentence)
	for _, marker := range stanceConditionalMarkers {
		if strings.HasPrefix(trimmed, marker) {
			return true
		}
	}
	return false
}

// utteranceQuestionAt reports whether the sentence containing the span asks a
// question rather than asserting a stance.
func utteranceQuestionAt(utterance []rune, quoteStart, quoteEnd int) bool {
	sentence := string(utterance[sentenceStart(utterance, quoteStart):sentenceEnd(utterance, quoteEnd)])
	if containsAny(sentence, stanceRhetoricalMarkers) {
		return true
	}
	for _, trail := range []string{"吗", "呢"} {
		if strings.HasSuffix(sentence, trail+"？") || strings.HasSuffix(sentence, trail+"?") {
			return true
		}
	}
	return false
}

// firstPersonQualifiedTime reports whether the text up to the core carries a
// time qualifier directly attached to a first-person stance statement whose
// verb the shared core itself carries.
func firstPersonQualifiedTime(text, core []rune, start int) bool {
	to := start + 1
	if to > len(text) {
		to = len(text)
	}
	window := string(text[clauseStart(text, start):to])
	for _, marker := range stanceTimeQualifiers {
		at := strings.Index(window, marker)
		if at < 0 {
			continue
		}
		if strings.HasPrefix(window[at+len(marker):], "我") &&
			containsAny(string(core), stanceStanceVerbs) {
			return true
		}
	}
	return false
}

// numeralRuns extracts maximal Arabic or Chinese numeral runs.
func numeralRuns(text string) []string {
	const digits = "0123456789零一二两三四五六七八九十百千万亿"
	var runs []string
	current := strings.Builder{}
	for _, r := range text {
		if strings.ContainsRune(digits, r) {
			current.WriteRune(r)
			continue
		}
		if current.Len() > 0 {
			runs = append(runs, current.String())
			current.Reset()
		}
	}
	if current.Len() > 0 {
		runs = append(runs, current.String())
	}
	return runs
}

// quoteStanceSupported decides whether the claim is grounded in the quotation
// inside this exact utterance, at any occurrence of the quotation.
func quoteStanceSupported(utterance, quote, claim string) bool {
	utteranceRunes := stanceRunes(utterance)
	quoteRunes := stanceRunes(quote)
	claimRunes := stanceRunes(claim)
	shared := longestSharedSpan(claimRunes, quoteRunes)
	var core []rune
	if shared.end-shared.start >= stanceCoreMinRunes {
		core = claimRunes[shared.start:shared.end]
	}
	for offset := 0; offset <= len(utteranceRunes)-len(quoteRunes); {
		at := indexRunes(utteranceRunes[offset:], quoteRunes)
		if at < 0 {
			return false
		}
		quoteStart := offset + at
		if quoteStanceSupportedAt(utteranceRunes, claimRunes, core, quoteStart, len(quoteRunes)) {
			return true
		}
		offset = quoteStart + 1
	}
	return false
}

func quoteStanceSupportedAt(utterance, claim, core []rune, quoteStart, quoteLen int) bool {
	if quoteStart+quoteLen > len(utterance) {
		return false
	}
	quoteEnd := quoteStart + quoteLen
	coreStart := quoteStart
	if len(core) > 0 {
		coreAt := indexRunes(utterance[quoteStart:quoteEnd], core)
		if coreAt < 0 {
			return false
		}
		coreStart = quoteStart + coreAt
	}
	if utteranceQuestionAt(utterance, quoteStart, quoteEnd) &&
		!containsAny(string(claim), stanceQuestionReportMarkers) {
		return false
	}
	if quoteUnderSentenceCondition(utterance, quoteStart) &&
		!containsAny(string(claim), stanceConditionalKeep) {
		return false
	}
	if quoteReportsOthers(utterance, quoteStart, utterance[quoteStart:quoteEnd]) {
		return false
	}
	// Numbers in the conclusion must match the utterance's own numerals
	// exactly; "100" inside "1000" is a different amount.
	utteranceNumerals := numeralRuns(string(utterance))
	for _, run := range numeralRuns(string(claim)) {
		if !containsString(utteranceNumerals, run) {
			return false
		}
	}
	if !claimPolarityMatches(utterance, claim, core, coreStart) {
		return false
	}
	// A time-qualified first-person stance cannot back a claim that drops the
	// qualifier.
	if firstPersonQualifiedTime(utterance, core, coreStart) &&
		!containsAny(string(claim), stanceTimeQualifiers) {
		return false
	}
	return true
}

// claimPolarityMatches compares the conclusion's polarity with the utterance
// and accepts only when both views agree:
//
//  1. The negation context right before the shared verbatim span matches on
//     both sides (precise when the conclusion repeats the quoted wording).
//  2. The negation-marker parity of the whole conclusion matches the parity
//     of the clause carrying the quotation. This also covers
//     proposition-phrase quotes that share no wording with the conclusion,
//     and negations that sit further back than the local window reaches.
//
// Without a shared span only the clause parity can decide.
func claimPolarityMatches(utterance, claim, core []rune, coreStart int) bool {
	clauseNegations := countNegations(string(utterance[clauseStart(utterance, coreStart):clauseEnd(utterance, coreStart)]))
	claimTotal := countNegations(string(claim)) % 2
	coreAt := indexRunes(claim, core)
	if coreAt < 0 {
		return claimTotal == clauseNegations%2
	}
	claimNegations, _ := scanBack(claim, coreAt)
	utteranceNegations, _ := scanBack(utterance, coreStart)
	local := (claimNegations%2 == 0) == (utteranceNegations%2 == 0)
	return local && claimTotal == clauseNegations%2
}

func clauseEnd(text []rune, start int) int {
	pos := start
	for pos < len(text) && !strings.ContainsRune(stanceClauseDelimiters, text[pos]) {
		pos++
	}
	return pos
}

func countNegations(text string) int {
	count := 0
	for _, r := range text {
		if strings.ContainsRune(stanceNegationMarkers, r) {
			count++
		}
	}
	return count
}

func indexRunes(haystack, needle []rune) int {
	if len(needle) == 0 {
		return -1
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if string(haystack[i:i+len(needle)]) == string(needle) {
			return i
		}
	}
	return -1
}

// sentenceGroundedInSource is the streaming counterpart: a cited sentence
// must keep the cited utterance's polarity on the shared verbatim span and
// must not fabricate numbers or drop the utterance's time qualifier. Every
// occurrence of the anchor in the utterance is tried, so an anchor that also
// appears in an unrelated clause cannot misbind the comparison.
func sentenceGroundedInSource(utterance, sentence string) bool {
	utteranceRunes := stanceRunes(utterance)
	sentenceRunes := stanceRunes(sentence)
	shared := longestSharedSpan(sentenceRunes, utteranceRunes)
	if shared.end-shared.start < stanceSentenceMinRunes {
		// The sentence paraphrases without a verbatim anchor; the
		// deterministic check cannot judge it and stays out of the way.
		return true
	}
	core := sentenceRunes[shared.start:shared.end]
	// A numeral in the sentence must match one of the utterance's numerals
	// exactly; "100" inside "1000" is a different amount.
	utteranceNumerals := numeralRuns(utterance)
	for _, run := range numeralRuns(string(sentenceRunes)) {
		if !containsString(utteranceNumerals, run) {
			return false
		}
	}
	sentenceNegations, sentenceTime := scanBack(sentenceRunes, shared.start)
	for at := indexRunes(utteranceRunes, core); at >= 0; {
		utteranceNegations, utteranceTime := scanBack(utteranceRunes, at)
		polarity := (sentenceNegations%2 == 0) == (utteranceNegations%2 == 0)
		droppedTime := utteranceTime != "" && sentenceTime == "" &&
			containsAny(string(core), stanceStanceVerbs)
		if polarity && !droppedTime {
			return true
		}
		next := indexRunes(utteranceRunes[at+1:], core)
		if next < 0 {
			break
		}
		at = at + 1 + next
	}
	// The anchor bound to one clause, but a paraphrase may carry the stance of
	// another clause in the same utterance ("…以前赞成，现在不赞成了"). Whole
	// utterance parity is the last deterministic signal.
	return countNegations(string(sentenceRunes))%2 == countNegations(utterance)%2
}

func containsString(runs []string, run string) bool {
	for _, candidate := range runs {
		if candidate == run {
			return true
		}
	}
	return false
}

var stanceCitationPattern = regexp.MustCompile(`\[库内 S\d+\]|\[E\d+\]`)

var stanceLibraryCitation = regexp.MustCompile(`\[库内 S(\d+)\]`)

var stanceTrailingCitation = regexp.MustCompile(`^\s*\[库内 S\d+\]`)

// personaStanceGate streams the answer sentence by sentence. A sentence that
// cites library evidence and contradicts that utterance — reversed polarity,
// fabricated numbers, a dropped time qualifier — is withheld before it ever
// reaches the reader, instead of being published and retracted later.
// Uncited sentences and labeled 【推演】 stay out of deterministic reach.
type personaStanceGate struct {
	hits    []contentsearch.Hit
	pending []rune
}

func newPersonaStanceGate(hits []contentsearch.Hit) *personaStanceGate {
	return &personaStanceGate{hits: hits}
}

func (g *personaStanceGate) Write(delta string) string {
	g.pending = append(g.pending, stanceRunes(delta)...)
	var released strings.Builder
	for {
		cut := -1
		for i, r := range g.pending {
			if strings.ContainsRune(stanceSentenceDelimiters, r) {
				cut = i + 1
				break
			}
		}
		if cut < 0 {
			break
		}
		// A citation marker that trails the sentence-final punctuation ("结论。")
		// belongs to that sentence: pull it into the verified span instead of
		// letting the bare marker pass as its own sentence.
		for cut < len(g.pending) {
			trailing := stanceTrailingCitation.FindStringSubmatch(string(g.pending[cut:]))
			if trailing == nil {
				break
			}
			cut += len(stanceRunes(trailing[0]))
		}
		sentence := string(g.pending[:cut])
		g.pending = g.pending[cut:]
		released.WriteString(g.verifySentence(sentence))
	}
	return released.String()
}

// Flush verifies whatever text remains after the last sentence boundary.
func (g *personaStanceGate) Flush() string {
	sentence := string(g.pending)
	g.pending = nil
	return g.verifySentence(sentence)
}

func (g *personaStanceGate) verifySentence(sentence string) string {
	if strings.Contains(sentence, personaInferenceMark) {
		return sentence
	}
	bare := stanceCitationPattern.ReplaceAllString(sentence, "")
	cited := false
	for _, match := range stanceLibraryCitation.FindAllStringSubmatch(sentence, -1) {
		n, err := strconv.Atoi(match[1])
		if err != nil || n < 1 || n > len(g.hits) {
			continue
		}
		cited = true
		// Every cited utterance must support the sentence; one contradiction
		// withholds it even when another citation happens to agree.
		if !sentenceGroundedInSource(g.hits[n-1].Text, bare) {
			return ""
		}
	}
	// Uncited sentences are outside deterministic reach and stay released.
	_ = cited
	return sentence
}
