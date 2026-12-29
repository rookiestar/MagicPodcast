// Package stance checks the polarity and scope of attributed speech.
package stance

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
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

// Written negations that are unambiguous as whole words. They are folded to a
// single negation rune before counting, so 并未/绝非 flip polarity while 未来
// and 非常 stay neutral.
var stanceNegationWords = []string{"并未", "从未", "尚未", "未曾", "绝非", "并非", "决非", "毫无", "从无"}

// Opposing stance verbs: a conclusion that swaps one for its opposite over the
// same object reverses the speaker even though neither side carries a
// negation morpheme.
var stanceAntonyms = [][2]string{
	{"赞成", "反对"}, {"支持", "反对"}, {"同意", "反对"}, {"喜欢", "讨厌"},
	{"接受", "拒绝"},
}

func foldNegationWords(text string) string {
	for _, word := range stanceNegationWords {
		text = strings.ReplaceAll(text, word, "不")
	}
	return text
}

// stanceAntonymSwapped reports whether the claim uses the opposite stance verb
// of one the utterance uses with the same polarity. "反对" restated as "不支持"
// keeps the stance; restated as "支持" it reverses it.
func stanceAntonymSwapped(utterance, claim string) bool {
	utteranceRunes, claimRunes := []rune(utterance), []rune(claim)
	for _, pair := range stanceAntonyms {
		for _, way := range [][2]string{{pair[0], pair[1]}, {pair[1], pair[0]}} {
			if strings.Contains(utterance, way[1]) {
				if strings.Contains(utterance, way[0]) && strings.Contains(claim, way[1]) &&
					dropsDecisionTime(utteranceRunes, claimRunes, []rune(way[1])) {
					return true
				}
				continue
			}
			if strings.Contains(claim, way[0]) {
				continue
			}
			said := indexRunes(utteranceRunes, []rune(way[0]))
			restated := indexRunes(claimRunes, []rune(way[1]))
			if said < 0 || restated < 0 {
				continue
			}
			saidNegations, _ := scanBack(utteranceRunes, said)
			restatedNegations, _ := scanBack(claimRunes, restated)
			if saidNegations%2 == restatedNegations%2 {
				return true
			}
		}
	}
	return false
}

// When both stances appear, the same topic can anchor opposite decisions.
// Check the time of the repeated decision itself, not just the shared topic.
func dropsDecisionTime(source, claim, verb []rune) bool {
	for at := indexRunes(claim, verb); at >= 0; at = nextAnchor(claim, verb, at) {
		_, when := scanBack(claim, at)
		decision := claim[at:clauseEnd(claim, at)]
		if len(decision) == len(verb) {
			continue
		}
		pos := indexRunes(source, decision)
		if pos < 0 {
			continue
		}
		for pos >= 0 {
			_, original := scanBack(source, pos)
			if original == "" || original == when {
				break
			}
			pos = nextAnchor(source, decision, pos)
		}
		if pos < 0 {
			return true
		}
	}
	return false
}

// A speaker can change their mind without repeating the object, as in
// "以前赞成自由投稿，现在不赞成了". Only the immediately following
// clause can inherit that object. A verb about a different subject, a
// reader's question or another speaker's claim cannot rescue a mismatch.
func restatesDecision(source, claim, anchor []rune, at, claimStart int) bool {
	end := clauseEnd(source, at)
	if end >= len(source) || !strings.ContainsRune("，,；;", source[end]) {
		return false
	}
	start := end + 1
	next := source[start:clauseEnd(source, start)]
	for _, word := range stanceStanceVerbs {
		verb := []rune(word)
		offset := indexRunes(anchor, verb)
		if offset < 0 || offset+len(verb) >= len(anchor) {
			continue
		}
		position := indexRunes(next, verb)
		if position < 0 {
			continue
		}
		rest := strings.TrimSpace(string(next[position+len(verb):]))
		if rest != "" && rest != "了" {
			continue
		}
		pos := start + position
		neg, marker := scanBack(source, pos)
		expected, when := scanBack(claim, claimStart+offset)
		if marker == "" || marker != when || neg%2 != expected%2 {
			continue
		}
		if !stanceNegatedAfter(source, pos+len(verb)) && !losesContext(source, claim, verb, pos, 0, len(source)) {
			return true
		}
	}
	return false
}

// stanceNegatedAfter reports whether the sentence carrying the span ends in a
// bare negated reply ("赞成加班？我不。"), which reverses the stance named
// before it.
func stanceNegatedAfter(text []rune, end int) bool {
	trim := func(value string) string {
		return strings.Trim(strings.TrimSpace(value), "。！？!?.，, ")
	}
	stop := sentenceEnd(text, end)
	tail := trim(string(text[end:stop]))
	if tail == "" && stop < len(text) {
		tail = trim(string(text[stop:sentenceEnd(text, stop)]))
	}
	for _, reply := range []string{"我不", "不", "我没有", "没有", "我不会", "不会"} {
		if tail == reply {
			return true
		}
	}
	return false
}

var stanceClauseDelimiters = "。！？；，,、\n：:！?"

const SentenceDelimiters = "。！？\n；"

var stanceRhetoricalMarkers = []string{"难道", "岂", "怎么能", "怎能", "怎么可以", "岂能"}

var stanceQuestionReportMarkers = []string{"？", "?", "难道", "岂", "反问", "质问", "疑问", "能否", "是否", "吗", "呢", "怎么", "为什么"}

var stanceConditionalMarkers = []string{"假定", "假设", "如果", "假如", "要是", "只要", "只有", "除非", "一旦", "万一", "倘若", "若"}

var stanceConditionalKeep = []string{"假定", "假设", "如果", "假如", "要是", "只要", "只有", "除非", "一旦", "万一", "倘若", "才", "若"}

var opinionReports = []string{"认为", "觉得"}
var assertionReports = append(opinionReports, "表示", "说", "主张")
var stanceSpeechVerbs = append(assertionReports, "讲", "问道", "问", "答道", "答", "喊", "称", "提到", "谈到", "写道", "转述", "念", "追问", "反问", "解释")

var stanceOtherSpeaker = []string{"同事", "主持人", "嘉宾", "来宾", "对方", "大家", "他", "她", "它"}

// Phrases that contain a speech verb but do not attribute words to anyone:
// spoken fillers that frame the speaker's own point ("就是说", "比如说",
// "坦白说") and nouns that share the verb's character ("问题").
var stanceNonReportingPhrases = []string{
	"也就是说", "就是说", "但是说", "可是说", "原因是说", "比如说", "譬如说", "例如说", "打个比方说", "比方说",
	"坦白说", "坦白讲", "老实说", "老实讲", "说实话", "说真的", "说白了", "说到底", "换句话说",
	"一般来说", "总的来说", "简单来说", "具体来说", "严格来说", "相对来说", "对我来说", "怎么说呢", "怎么说",
	"所以说", "你要说", "要说", "应该说", "可以说", "不得不说", "话说", "再说",
	"问题", "学问", "顾问",
}

var stanceTimeQualifiers = []string{"几年前", "几个月前", "年前", "去年", "前年", "上个月", "过去", "以前", "此前", "之前", "先前", "早先", "曾经", "原本", "原先", "当初", "当时", "那时候", "那会儿", "现在", "如今", "目前", "而今", "当下"}

var stanceStanceVerbs = []string{"赞成", "反对", "支持", "同意", "觉得", "认为", "喜欢"}

var stanceSelfReports = []string{"我说", "我讲", "我提", "我答", "我称", "我表示"}

type stanceSpan struct {
	start, end int // rune offsets into the first text
}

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

func isCalendarYear(digits []rune) bool {
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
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
			if r == '年' && pos >= 4 && isCalendarYear(text[pos-4:pos]) {
				timeMarker = string(text[pos-4 : pos+1])
				continue
			}
			for _, marker := range stanceTimeQualifiers {
				markerRunes := []rune(marker)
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
	for pos > 0 && !strings.ContainsRune(SentenceDelimiters, text[pos-1]) {
		pos--
	}
	return pos
}

func sentenceEnd(text []rune, from int) int {
	pos := from
	for pos < len(text) {
		if strings.ContainsRune(SentenceDelimiters, text[pos]) {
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
			// A closing quote immediately after a sentence boundary can start
			// a new, independently voiced assertion.
			return quoteStart < 2 || !strings.ContainsRune(SentenceDelimiters, utterance[quoteStart-2])
		}
	}
	prefix := string(quote)
	if at := strings.IndexAny(prefix, stanceClauseDelimiters); at >= 0 {
		prefix = prefix[:at]
	}
	// Check the nearest attribution, even if the extracted quote starts
	// with a first-person pronoun inside another person's reported speech.
	head := string(maskNonReportingPhrases(utterance[sentenceStart(utterance, quoteStart):quoteStart]))
	verbAt := -1
	for _, verb := range stanceSpeechVerbs {
		if at := strings.LastIndex(head, verb); at > verbAt {
			verbAt = at
		}
	}
	if verbAt < 0 {
		return false
	}
	before := strings.TrimSpace(head[:verbAt])
	// A first-person object ("我听小陈说") does not own the embedded claim.
	// When a speaker answers a question in the next clause, use that clause.
	if strings.HasPrefix(prefix, "我") && strings.ContainsAny(head[verbAt:], "，,；;") &&
		(containsAny(prefix, stanceSpeechVerbs) || strings.HasPrefix(prefix, "我只") && containsAny(prefix, stanceStanceVerbs)) {
		return false
	}
	for _, subject := range []string{"我", "我们", "我自己", "本人", "我也", "我当时", "我当时在想", "我个人", "我就是", "我倒", "我想"} {
		if strings.HasSuffix(before, subject) {
			return false
		}
	}
	return true
}

// A streaming answer can repeat a reporting verb as part of its shared
// span ("小陈认为…" -> "我认为…"). Include that verb in the context when
// comparing subjects. An intact report attributed to its author is valid.
func dropsAttribution(source, claim, anchor []rune, at int) bool {
	if at == 0 {
		return false
	}
	start := sentenceStart(source, at)
	contextEnd := at
	// Check the position of an embedded assertion, not the speaker's
	// introductory question or framing of a conversation.
	if !containsAny(string(source[start:at+len(anchor)]), assertionReports) {
		return false
	}
	for _, verb := range assertionReports {
		if strings.HasPrefix(string(anchor), verb) {
			contextEnd = at + len([]rune(verb))
			break
		}
	}
	if !quoteReportsOthers(source, contextEnd, source[contextEnd:at+len(anchor)]) {
		return false
	}
	// The cited speaker and reporting predicate must survive together.
	return !strings.Contains(string(claim), strings.TrimSpace(string(source[start:at+len(anchor)])))
}

// maskNonReportingPhrases hides phrases that contain a speech verb but name no
// speaker. A phrase right after another speaker ("他就是说", "主持人的意思就是说")
// stays visible, so that report is still caught.
func maskNonReportingPhrases(head []rune) []rune {
	out := append([]rune(nil), head...)
	for _, phrase := range stanceNonReportingPhrases {
		p := []rune(phrase)
		for from := 0; from < len(out); {
			at := indexRunes(out[from:], p)
			if at < 0 {
				break
			}
			at += from
			window := out[max(clauseStart(out, at), at-6):at]
			if !containsAny(string(window), stanceOtherSpeaker) {
				for i := range p {
					out[at+i] = '·'
				}
			}
			from = at + len(p)
		}
	}
	return out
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
	// quoteEnd is exclusive. Starting at it would borrow the next
	// sentence's mood when the quotation includes its final punctuation.
	last := max(quoteStart, quoteEnd-1)
	sentence := string(utterance[sentenceStart(utterance, quoteStart):sentenceEnd(utterance, last)])
	if containsAny(sentence, stanceRhetoricalMarkers) {
		return true
	}
	if strings.HasSuffix(sentence, "？") || strings.HasSuffix(sentence, "?") {
		if strings.HasSuffix(strings.TrimRight(sentence, "?？"), "吗") || strings.HasSuffix(strings.TrimRight(sentence, "?？"), "呢") {
			return true
		}
		// A follow-up question after a comma need not turn the earlier assertion into a question.
		stop := clauseEnd(utterance, quoteStart)
		if stop >= len(utterance) || !strings.ContainsRune("?？", utterance[stop]) {
			return false
		}
		end := sentenceEnd(utterance, last)
		if end < len(utterance) && strings.HasPrefix(strings.TrimSpace(string(utterance[end:sentenceEnd(utterance, end)])), "因为") && strings.HasPrefix(sentence, "为什么我") {
			return false
		}
		return containsAny(sentence, stanceStanceVerbs)
	}
	return false
}

// Treat a space before a Chinese scale as typography, not a boundary
// between two amounts. Never join adjacent numbers or strip the scale.
var spacedScale = regexp.MustCompile(`([0-9])[ 	　]+([万亿])`)

// numeralRuns extracts maximal Arabic or Chinese numeral runs.
func numeralRuns(text string) []string {
	const digits = "0123456789零一二两三四五六七八九十百千万亿"
	var runs []string
	current := strings.Builder{}
	for _, r := range spacedScale.ReplaceAllString(text, "${1}${2}") {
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
func QuoteSupported(utterance, quote, claim string) bool {
	utterance, quote, claim = foldNegationWords(utterance), foldNegationWords(quote), foldNegationWords(claim)
	utteranceRunes := []rune(utterance)
	quoteRunes := []rune(quote)
	claimRunes := []rune(claim)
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
		quoteEnd := quoteStart + len(quoteRunes)
		// The same words can occur in a hypothetical and then in the
		// speaker's own answer. Stay strictly inside the cited fragment.
		if len(core) == 0 {
			if quoteStanceSupportedAt(utteranceRunes, claimRunes, core, quoteStart, quoteEnd, quoteStart) {
				return true
			}
		} else {
			for pos := indexRunes(quoteRunes, core); pos >= 0; pos = nextAnchor(quoteRunes, core, pos) {
				if quoteStanceSupportedAt(utteranceRunes, claimRunes, core, quoteStart, quoteEnd, quoteStart+pos) {
					return true
				}
			}
		}
		offset = quoteStart + 1
	}
	return false
}

func quoteStanceSupportedAt(utterance, claim, core []rune, quoteStart, quoteEnd, coreStart int) bool {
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
	if losesContext(utterance, claim, core, coreStart, quoteStart, quoteEnd) {
		return false
	}
	sentence := string(utterance[sentenceStart(utterance, quoteStart):sentenceEnd(utterance, quoteEnd)])
	if stanceAntonymSwapped(sentence, string(claim)) {
		return false
	}
	// "赞成加班？我不。" names a stance only to reject it.
	negatedAfter := stanceNegatedAfter(utterance, quoteEnd)
	if negatedAfter && countNegations(string(claim))%2 == 0 {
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
	// A complete sentence can contain clauses of opposite polarity. A
	// verbatim match preserves both, even after a separate introduction.
	verbatim := sentenceStart(utterance, quoteStart) == quoteStart &&
		sentenceEnd(utterance, quoteStart) == quoteEnd &&
		string(utterance[quoteStart:quoteEnd]) == string(claim)
	if !verbatim && !claimPolarityMatches(utterance, claim, core, coreStart) {
		if negatedAfter || countNegations(string(claim)) != 1 ||
			countNegations(string(utterance[clauseStart(utterance, coreStart):clauseEnd(utterance, coreStart)])) != 0 {
			return false
		}
		quote := utterance[quoteStart:quoteEnd]
		if len(core) < stanceSentenceMinRunes {
			if !shortConditionalDecision(utterance, quoteStart, quoteEnd, claim, core, coreStart) {
				return false
			}
		} else if !sameQuestionSubject(quote, claim, core, coreStart-quoteStart) &&
			!sameNegatedConclusion(utterance, claim, quoteStart, coreStart+len(core), quoteEnd) {
			return false
		}
	}
	// A time-qualified first-person stance cannot back a claim that drops the
	// qualifier.
	_, when := scanBack(utterance, coreStart)
	if when != "" && containsAny(string(core), stanceStanceVerbs) && !strings.Contains(string(claim), when) {
		return false
	}
	return true
}

// Multi-clause claims may carry negation in a different clause from
// the quote. Permit exact restatements with equivalent limiting phrases.
func alignedClauses(utterance, claim string) bool {
	normalize := strings.NewReplacer("那只是", "只限于", "只是", "只限于")
	return strings.ContainsAny(utterance, "，,；") && normalize.Replace(utterance) == normalize.Replace(claim)
}

// A short negative decision can tie with the introduction for longest
// overlap when the speaker's final particle is omitted. For that tie
// require the whole conditional and decision, not just matching polarity.
func shortConditionalDecision(text []rune, begin, end int, claim, core []rune, at int) bool {
	if len(core) < 4 {
		return false
	}
	head, rest, ok := strings.Cut(strings.TrimRight(string(claim), "。"), "，")
	if !ok || len(head) == 0 {
		return false
	}
	condition, decision, ok := strings.Cut(rest, "，")
	if !ok || !strings.HasPrefix(condition, "哪怕") {
		return false
	}
	who, n := utf8.DecodeRuneInString(head)
	if who != '他' && who != '她' || !strings.HasPrefix(decision, string(who)) {
		return false
	}
	intro := "我" + head[n:]
	start := clauseStart(text, at)
	if start < begin {
		return false
	}
	stop := clauseEnd(text, at)
	if stop >= end || strings.TrimSuffix(string(text[start:stop]), "说") != intro {
		return false
	}
	split := clauseEnd(text, stop+1)
	if split >= end {
		return false
	}
	limit := clauseEnd(text, split+1)
	if limit > end || strings.Trim(string(text[limit:end]), "。！") != "" || limit < len(text) && strings.ContainsRune("？?", text[limit]) || quoteReportsOthers(text, split+1, text[split+1:limit]) {
		return false
	}
	predicate := strings.TrimPrefix(decision, string(who))
	if len([]rune(predicate)) < len(core) || strings.TrimRight(string(text[split+1:limit]), "啊呀") != "我"+predicate {
		return false
	}
	// Resolve a shifted time reference only inside a recalled thought.
	original := string(text[stop+1 : split])
	if !strings.HasPrefix(original, "哪怕") {
		return false
	}
	object := strings.TrimSuffix(original, "我")
	if object != original {
		original = object + string(who)
	}
	if strings.Contains(intro, "当时") {
		original = strings.Replace(original, "现在", "那时", 1)
	}
	if original == condition {
		return true
	}
	for _, pronoun := range []string{"他", "她"} {
		tail, ok := strings.CutPrefix(original, "哪怕"+pronoun)
		if !ok || len([]rune(tail)) < 3 || !strings.HasSuffix(condition, tail) {
			continue
		}
		actor := strings.TrimSuffix(strings.TrimPrefix(condition, "哪怕"), tail)
		return actor == "对方" || len([]rune(actor)) >= 2 && strings.Contains(string(text[:start]), actor)
	}
	return false
}

// A reported question can repeat a negative qualifier on its subject
// ("没有执照的人") in a different clause from the predicate. Comparing the
// whole report to just the predicate would count that qualifier as a reversal.
var negativeSubject = regexp.MustCompile(`没有[\p{Han}]{1,8}的人`)

func sameQuestionSubject(quote, claim, core []rune, coreStart int) bool {
	// Only an intact predicate in a separate clause can qualify. Never
	// discount a second negation or one added to the predicate itself.
	if !strings.ContainsAny(string(quote), "？?") ||
		clauseStart(quote, coreStart) != coreStart || clauseEnd(quote, coreStart) != coreStart+len(core) ||
		coreStart+len(core) == len(quote) {
		return false
	}
	at := indexRunes(claim, core)
	if at < 0 || clauseEnd(claim, at) != at+len(core) {
		return false
	}
	before := string(claim[:clauseStart(claim, at)])
	subject := negativeSubject.FindString(before)
	source := string(quote[:coreStart])
	return subject != "" && strings.Contains(source, subject) &&
		strings.Contains(string(claim), "是否") && strings.Contains(before, "问")
}

// The longest overlap may describe the setting. Locate the single
// negation in the report itself, then compare the entire decision against
// a complete clause inside this quotation, even if the longest overlap
// is in an explanation after the reported decision.
func sameNegatedConclusion(text, claim []rune, begin, after, end int) bool {
	pos := 0
	for pos < len(claim) && !strings.ContainsRune(stanceNegationMarkers, claim[pos]) {
		pos++
	}
	start, stop := clauseStart(claim, pos), clauseEnd(claim, pos)
	if stop-start < 5 || (stop < len(claim) && strings.ContainsRune("？?", claim[stop])) {
		return false
	}
	conclusion := string(claim[start:stop])
	tail := strings.Trim(string(claim[stop:]), "。！. ，,")
	prefix := string(claim[:start])
	for i := begin; i < end; i++ {
		if !strings.ContainsRune(stanceClauseDelimiters, text[i]) {
			continue
		}
		limit := clauseEnd(text, i+1)
		if limit > end || (limit < len(text) && strings.ContainsRune("？?", text[limit])) {
			continue
		}
		clause := strings.TrimSuffix(strings.TrimSuffix(string(text[i+1:limit]), "啊"), "呀")
		if countNegations(clause) != 1 || (tail != "" && !quotedExplanation(text[limit:end], tail)) {
			continue
		}
		context := string(text[sentenceStart(text, i):i])
		if strings.Contains(context, "哪怕") && !strings.Contains(prefix, "哪怕") ||
			quoteUnderSentenceCondition(text, i+1) && !containsAny(prefix, stanceConditionalKeep) {
			continue
		}
		if i >= after && start > 0 && speakerConclusion(clause, conclusion) &&
			!quoteReportsOthers(text, i+1, text[i+1:limit]) {
			return true
		}
		if matchesReportedDecision(clause, string(claim[:stop]), text[begin:i]) {
			return true
		}
	}
	return false
}

// A comma between the speech verb and its complement is optional.
// Require both the attribution and a shared description of the speaker;
// the explanation alone cannot establish who expressed the judgment.
func matchesReportedDecision(clause, report string, context []rune) bool {
	lead, decision, ok := strings.Cut(clause, "说")
	attribution := strings.TrimPrefix(lead, "都在")
	if !ok || countNegations(lead) != 0 || len([]rune(attribution)) < 2 {
		return false
	}
	speaker, rest, ok := strings.Cut(report, attribution)
	if !ok {
		return false
	}
	shared := longestSharedSpan([]rune(speaker), context)
	if shared.end-shared.start < stanceSentenceMinRunes {
		return false
	}
	rest = strings.TrimLeft(strings.TrimPrefix(rest, "说"), " ，,：:")
	if rest == decision {
		return true
	}
	action, ok := strings.CutPrefix(decision, "当时")
	if !ok || !strings.HasSuffix(rest, action) {
		return false
	}
	when := strings.TrimSuffix(rest, action)
	for _, marker := range []string{"那时候", "那会儿"} {
		if period, ok := strings.CutSuffix(when, marker); ok && period != "" && strings.Contains(string(context), period+"的") {
			return true
		}
	}
	return false
}

var spokenFiller = regexp.MustCompile(`^(其实|确实|是|在|些|啊什么|了)`)

// A trailing explanation must be traceable to one subsequent clause.
// Only skip conversational filler; a subsequence match alone could drop
// a condition or turn a possibility into a fact.
func quotedExplanation(rest []rune, tail string) bool {
	if strings.ContainsAny(tail, stanceClauseDelimiters) {
		return false
	}
	if strings.HasPrefix(tail, "那时") {
		tail = "当时" + strings.TrimPrefix(tail, "那时")
	}
	tail = strings.ReplaceAll(strings.ReplaceAll(tail, "去做", "做"), "了", "")
	for _, part := range strings.FieldsFunc(string(rest), func(r rune) bool { return strings.ContainsRune(stanceClauseDelimiters, r) }) {
		span := longestSharedSpan([]rune(tail), []rune(part))
		if span.end-span.start < 5 {
			continue
		}
		remaining := tail
		part = strings.ReplaceAll(strings.TrimPrefix(part, "但"), "去做", "做")
		for part != "" && remaining != "" {
			r, n := utf8.DecodeRuneInString(part)
			if next, ok := strings.CutPrefix(remaining, string(r)); ok {
				part, remaining = part[n:], next
				continue
			}
			filler := spokenFiller.FindString(part)
			if filler == "" {
				break
			}
			part = part[len(filler):]
		}
		if remaining == "" && (part == "" || (part == "情" && strings.HasSuffix(tail, "事"))) {
			return true
		}
	}
	return false
}

// Only a speaker's own first person can shift to a third-person report.
// Keep the full predicate, including adverbs and the object.
func speakerConclusion(clause, conclusion string) bool {
	if clause == conclusion {
		return true
	}
	for _, subject := range []string{"他", "她"} {
		if predicate, ok := strings.CutPrefix(conclusion, subject); ok {
			return (len([]rune(predicate)) >= 5 && predicate == clause) || "我"+predicate == clause
		}
	}
	return false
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
	clause := string(utterance[clauseStart(utterance, coreStart):clauseEnd(utterance, coreStart)])
	clauseNegations := countNegations(clause)
	verbatimSelf := strings.HasPrefix(clause, "我") && strings.TrimRight(string(claim), "。") == clause
	claimTotal := countNegations(string(claim)) % 2
	// Check that the conclusion has not promoted a negated neighbouring
	// clause to an affirmative even if the model quoted a different clause.
	for _, c := range strings.FieldsFunc(string(utterance), func(r rune) bool { return strings.ContainsRune("，,；。", r) }) {
		if countNegations(c)%2 == 0 {
			continue
		}
		// A separate question or a different speaker's negation of the
		// same position cannot override a literal first-person answer.
		if verbatimSelf && independentResponse(c, clause) {
			continue
		}
		span := longestSharedSpan([]rune(c), claim)
		if span.end-span.start < 4 {
			continue
		}
		anchor := []rune(c)[span.start:span.end]
		local, _ := scanBack([]rune(c), span.start)
		stated, _ := scanBack(claim, indexRunes(claim, anchor))
		if stated%2 != local%2 {
			return false
		}
	}
	if claimTotal != clauseNegations%2 && alignedClauses(string(utterance), string(claim)) {
		return true
	}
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

// A speaker's “你能…吗？” can be reported as “你能不能…？”.
// The longest exact span starts at the second 能, so scanBack sees
// the interrogative 不 just before it. Require the same subject and
// modal in two direct questions, never a negative assertion.
func repeatedQuestionModal(source, claim []rune, at, start, length int) bool {
	if start < 3 || at < 1 || claim[start-1] != '不' || claim[start-2] != claim[start] ||
		!strings.ContainsRune("能会", claim[start]) {
		return false
	}
	// Only the modal and the trailing question particle may differ.
	// In particular, 可能不能 is not a repeated modal.
	prefix := string(claim[:start-2])
	before := string(source[:at])
	sameSubject := false
	for _, pronoun := range []string{"你", "我", "他", "她", "它", "你们", "我们", "他们", "她们", "它们"} {
		if strings.HasSuffix(prefix, pronoun) && strings.HasSuffix(before, pronoun) {
			sameSubject = true
			break
		}
	}
	tail := string(source[at+length : sentenceEnd(source, at+length)])
	end := strings.TrimSpace(string(claim[start+length:]))
	return sameSubject && (tail == "吗？" || tail == "吗?") && (end == "？" || end == "?")
}

// sentenceGroundedInSource is the streaming counterpart: a cited sentence
// must keep the cited utterance's polarity on the shared verbatim span and
// must not fabricate numbers or drop the utterance's time qualifier. Every
// occurrence of the anchor in the utterance is tried, so an anchor that also
// appears in an unrelated clause cannot misbind the comparison.
func SentenceSupported(utterance, sentence string) bool {
	utterance, sentence = foldNegationWords(utterance), foldNegationWords(sentence)
	if stanceAntonymSwapped(utterance, sentence) {
		return false
	}
	utteranceRunes := []rune(utterance)
	sentenceRunes := []rune(sentence)
	shared := longestSharedSpan(sentenceRunes, utteranceRunes)
	core := sentenceRunes[shared.start:shared.end]
	// Short decisions such as 支持扩张 still carry a stance. Do not
	// interpret a coincidental short overlap in an ordinary paraphrase.
	if len(core) < stanceSentenceMinRunes && (len(core) < 4 || !containsAny(string(core), stanceStanceVerbs)) {
		return true
	}
	// A numeral in the sentence must match one of the utterance's numerals
	// exactly; "100" inside "1000" is a different amount.
	utteranceNumerals := numeralRuns(utterance)
	for _, run := range numeralRuns(string(sentenceRunes)) {
		if !containsString(utteranceNumerals, run) {
			return false
		}
	}
	sentenceNegations, sentenceTime := scanBack(sentenceRunes, shared.start)
	for at := indexRunes(utteranceRunes, core); at >= 0; at = nextAnchor(utteranceRunes, core, at) {
		if losesContext(utteranceRunes, sentenceRunes, core, at, 0, len(utteranceRunes)) && !repeatedQuestionModal(utteranceRunes, sentenceRunes, at, shared.start, len(core)) {
			continue
		}
		utteranceNegations, utteranceTime := scanBack(utteranceRunes, at)
		if stanceNegatedAfter(utteranceRunes, at+len(core)) {
			utteranceNegations++
		}
		polarity := (sentenceNegations%2 == 0) == (utteranceNegations%2 == 0)
		if !polarity && sentenceNegations == 1 && utteranceNegations == 0 {
			polarity = repeatedQuestionModal(utteranceRunes, sentenceRunes, at, shared.start, len(core))
		}
		droppedTime := utteranceTime != "" && sentenceTime != utteranceTime &&
			containsAny(string(core), stanceStanceVerbs)
		if (polarity && !droppedTime) || restatesDecision(utteranceRunes, sentenceRunes, core, at, shared.start) {
			return true
		}
	}
	return false
}

func containsString(runs []string, run string) bool {
	for _, candidate := range runs {
		if candidate == run {
			return true
		}
	}
	return false
}

// Preserve both actions and the ordering in a conditional instruction.
// An instruction to wait until a prerequisite is met can also be
// expressed as a positive sequence (“先…再…”).
func orderedAdvice(speech, quote, claim string) bool {

	before, after, ok := strings.Cut(strings.TrimRight(quote, "。！"), "之前不要急着")
	if !ok || !QuoteSupported(speech, quote, quote) {
		return false
	}
	prefix, action, ok := strings.Cut(strings.TrimRight(claim, "。！"), "再")
	if !ok || len([]rune(action)) < 2 {
		return false
	}
	if action == "扩张" && after == "扩招" {
		action = after
	}
	if action != after {
		return false
	}
	qualifier, step, ok := strings.Cut(prefix, "先")
	if !ok || len([]rune(step)) < 2 || !strings.HasSuffix(before, step) {
		return false
	}
	constraint := strings.TrimSuffix(before, step)
	if !strings.HasPrefix(qualifier, constraint) {
		return false
	}
	switch strings.TrimPrefix(qualifier, constraint) {
	case "", "要", "更要", "坚持", "更要坚持", "应当", "应该":
		return true
	}
	return false
}

// Possession ("我的同事") and indirect objects ("他告诉我") do not
// establish a first-person subject. Modifiers on the speaker's own
// predicate, on the other hand, need not be repeated verbatim.
var otherOwner = regexp.MustCompile(`^(?:的|们的|同事|同伴|朋友|同学|家人|老师|老板|团队|同僚|同仁|父亲|母亲|爸|妈|哥|姐|弟|妹|妻子|丈夫|爱人|孩子|儿子|女儿|邻居|同桌|组长|搭档|助理|们组|们班|们公司)`)

// “同事以为我支持”中的“我”处在假设内。仅检查当前分句，
// 同一人后续的明确表态仍可作为独立证据。
// 可以为某人做事 does not introduce a belief.
var assumedPosition = regexp.MustCompile(`(?:^|[^可])以为|假设|假定|猜测|推测`)

func firstPersonOwner(subject string) bool {
	if strings.HasPrefix(subject, "本人") {
		return !strings.HasPrefix(subject, "本人的")
	}
	pos := strings.LastIndex(subject, "我")
	return pos >= 0 && !otherOwner.MatchString(subject[pos+len("我"):])
}

var introducesOwnWords = regexp.MustCompile(`(?:^|[，,])\s*(?:我(?:自己|本人|亲口|当时)?|本人)(?:说|说过|写道|表示|回答|强调|的原话是)[：:]?$`)

// Direct speech can be attributed on either side of the cited span.
// Inspect the enclosing sentence, including any text outside the quotation.
func losesQuotationFrame(source []rune, start, at, end int) bool {
	head := strings.TrimSpace(string(source[start:at]))
	if sep := strings.LastIndexAny(head, "：:"); sep >= 0 && containsAny(head[:sep], []string{"引用", "摘录", "转述", "复述", "留言", "来信", "原话"}) && !introducesOwnWords.MatchString(head) {
		return true
	}
	for _, bounds := range [][2]string{{"“", "”"}, {"「", "」"}, {"『", "』"}, {"‘", "’"}} {
		open := strings.LastIndex(head, bounds[0])
		if open <= strings.LastIndex(head, bounds[1]) {
			continue
		}
		if _, tail, closed := strings.Cut(string(source[at:end]), bounds[1]); closed {
			return !ownsQuotation.MatchString(strings.TrimSpace(tail)) && !introducesOwnWords.MatchString(strings.TrimSpace(head[:open]))
		}
	}
	return false
}

var ownsQuotation = regexp.MustCompile(`^(?:是|就是)我(?:自己|本人|亲口)?(?:说的|写的|的原话)`)
var rejectsWording = regexp.MustCompile(`^(?:这(?:种|个|样的|句)|那(?:种|个|句))?(?:说法|表述|判断|解读|结论|话)(?:是|并)?(?:不准确|不对|不属实|不成立|有误|错误)`)

func independentResponse(line, clause string) bool {
	for _, verb := range stanceStanceVerbs {
		target, found := strings.CutPrefix(clause, "我"+verb)
		if !found || target == "" {
			continue
		}
		// Negating the opposite position is compatible with the original.
		for _, pair := range stanceAntonyms {
			if (pair[0] == verb && strings.HasSuffix(line, "不"+pair[1]+target)) || (pair[1] == verb && strings.HasSuffix(line, "不"+pair[0]+target)) {
				return true
			}
		}
		prefix, object, ok := strings.Cut(line, verb)
		if !ok {
			return false
		}
		if rest, _, asked := strings.Cut(object, "？"); asked && strings.TrimSuffix(rest, "吗") == target {
			return true
		}
		if object != target {
			return false
		}
		if label, _, named := strings.Cut(prefix, "："); named && slices.Contains(stanceOtherSpeaker, label) {
			return true
		}
		return containsAny(prefix, stanceOtherSpeaker) && !firstPersonOwner(prefix)
	}
	return false
}

// A correction can only qualify the immediately preceding position. Require
// an explicit reference or a first-person withdrawal, not another person's
// disagreement or a general mention of speech earlier in the interview.
const statementReference = `(?:这|上|前|刚才这|刚才那|前面这)(?:句(?:话)?|个说法|个观点|个判断|一说法|番话|个想法)`

var explicitCorrection = regexp.MustCompile(`^(?:` + statementReference + `|这)?(?:` +
	`我(?:要|得)?(?:收回|撤回)(?:(?:刚才|刚刚)?的?(?:这|那|上|前|上一|前一)句话?)?了?|` +
	`(?:并)?不代表我(?:自己|本人)?的(?:个人)?(?:观点|立场|意见|想法)|` +
	`(?:只|仅)?是我?(?:引用的(?:反面例子|反例)|转述(?:别人|他人)的(?:意见|原话|立场))|` +
	`(?:纯属|完全是|是)(?:误传|误解|误读))$`)

// Return the adjacent assertion only. Do not attach an answer to a
// question, and do not cross a speaker label or an unrelated clause.
func nextAssertion(text []rune, end int) (string, int) {
	for end < len(text) && strings.ContainsRune("。！；，,;”」』 \n\t", text[end]) {
		end++
	}
	stop := clauseEnd(text, end)
	if stop < len(text) && strings.ContainsRune("？?", text[stop]) {
		return "", stop
	}
	return strings.TrimSpace(string(text[end:stop])), stop
}

func dropsCorrection(source []rune, answer string, at int) bool {
	end := clauseEnd(source, at)
	reply, stop := nextAssertion(source, end)
	if reply == "" || strings.Contains(answer, reply) {
		return false
	}
	if explicitCorrection.MatchString(reply) {
		return true
	}

	// A change of mind must concern the same speaker and object. Explicit
	// dates on the original position remain available for historical recall.
	first := strings.TrimSpace(string(source[clauseStart(source, at):end]))
	target, ok := strings.CutPrefix(first, "我")
	if !ok {
		return false
	}
	if reply == "我不"+target || reply == "我不再"+target {
		return true
	}
	if reply == "现在我改变主意了" || reply == "现在我改变了看法" {
		reply, _ = nextAssertion(source, stop)
		if reply == "" || strings.Contains(answer, reply) {
			return false
		}
	} else if !strings.HasPrefix(reply, "现在我") && !strings.HasPrefix(reply, "我现在") {
		return false
	}
	current, own := strings.CutPrefix(strings.TrimPrefix(reply, "现在"), "我")
	if !own {
		return false
	}
	current = strings.TrimPrefix(current, "现在")
	if current == "不"+target || current == "不再"+target {
		return true
	}
	if positive, negative := strings.CutPrefix(target, "不"); negative && current == positive {
		return true
	}
	for _, pair := range stanceAntonyms {
		for _, verb := range pair {
			object, found := strings.CutPrefix(target, verb)
			if !found || object == "" {
				continue
			}
			opposite := pair[0]
			if verb == opposite {
				opposite = pair[1]
			}
			if current == opposite+object {
				return true
			}
		}
	}
	return false
}

// Compare the subject at the shared predicate. When the speaker names
// someone else's position and then switches to their own response, the
// first position must keep its owner. An interviewer asking about a
// decision is not evidence that the speaker made that decision.
// Objecting to two changes together does not establish an objection
// to either change independently. Compare both objects, allowing the
// conjunction to vary and a generic suffix such as 的做法 to be omitted.
var jointActions = regexp.MustCompile(`^(.+?)(?:和|与|以及)(.+)$`)

func dropsJointDecision(clause, answer string) bool {
	for _, verb := range stanceStanceVerbs {
		_, actions, found := strings.Cut(clause, verb+"同时")
		if !found || !strings.Contains(answer, verb) {
			continue
		}
		both := jointActions.FindStringSubmatch(strings.TrimSuffix(actions, "的做法"))
		if both == nil {
			continue
		}
		for _, link := range []string{"和", "与", "以及"} {
			if strings.Contains(answer, verb+"同时"+both[1]+link+both[2]) {
				return false
			}
		}
		return true
	}
	return false
}

func dropsStanceSubject(source []rune, answer string, anchor []rune, at int) bool {
	begin := clauseStart(source, at)
	stop := clauseEnd(source, at)
	clause := string(source[begin:stop])
	if dropsJointDecision(clause, answer) {
		return true
	}
	for _, verb := range stanceStanceVerbs {
		offset := strings.Index(clause, verb)
		if offset < 0 || !strings.Contains(string(anchor), verb) {
			continue
		}
		subject := strings.TrimSpace(clause[:offset])
		if strings.Contains(string(maskNonReportingPhrases([]rune(subject))), "问") && !containsAny(answer, stanceQuestionReportMarkers) {
			return true
		}
		// 主语属于当前谓词；“我同事”“我的同伴”中的“我”不是作决定的人。
		// Without a comma the subject may include the entire premise.
		// Only drop the connective when the owner and 才 remain together.
		if rest, ok := strings.CutPrefix(subject, "只有"); ok && strings.HasSuffix(rest, "才") && strings.Contains(answer, rest+verb) {
			subject = rest
		}
		if subject == "" || strings.Contains(answer, subject) {
			return false
		}
		// Keep the framing speaker even when an additive 也 is omitted.
		if rest, ok := strings.CutPrefix(subject, "我也"); ok && strings.Contains(answer, "我"+rest+verb) {
			return false
		}
		return assumedPosition.MatchString(subject) || !firstPersonOwner(subject)
	}
	return false
}

// "只有甲，我才支持乙" can also be quoted as "支持乙的条件是甲".
// Match the entire predicate and premise. An overlap with just one of
// them cannot establish who made the decision or which way it goes.
func namesPrerequisite(sentence, answer string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSuffix(sentence, "。"), "只有")
	if !ok {
		return false
	}
	premise, result, ok := strings.Cut(rest, "，我才")
	if !ok || premise == "" || strings.ContainsAny(premise+result, stanceClauseDelimiters) {
		return false
	}
	verb := strings.TrimPrefix(result, "不")
	if !strings.HasPrefix(verb, "支持") && !strings.HasPrefix(verb, "反对") &&
		!strings.HasPrefix(verb, "同意") && !strings.HasPrefix(verb, "赞成") {
		return false
	}
	claim := strings.TrimSuffix(answer, "。")
	return claim == result+"的条件是"+premise || claim == result+"的必要条件是"+premise
}

// A decision may be qualified after it is stated. Bind only the
// immediately following premise, not an unrelated later sentence.
func dropsTrailingPremise(sentence []rune, answer string, at int) bool {
	end := clauseEnd(sentence, at)
	if end >= len(sentence) || !strings.ContainsRune("，,", sentence[end]) {
		return false
	}
	tail := strings.TrimSpace(string(sentence[end+1 : clauseEnd(sentence, end+1)]))
	premise, ok := strings.CutPrefix(tail, "前提是")
	if !ok || premise == "" || strings.Contains(answer, tail) {
		return false
	}
	// 前提是甲 expresses a necessary condition. 只要甲 would make it sufficient.
	return !conditionPreserved("只有", premise, answer)
}

func dropsCondition(sentence []rune, answer string, at int) bool {
	if dropsTrailingPremise(sentence, answer, at) {
		return true
	}

	// An introduction may precede the premise. Check it where it actually starts,
	// not just at the beginning of the entire sentence.
	for start := 0; start <= at; start = clauseEnd(sentence, start) + 1 {
		if dropsLeadingCondition(sentence[start:], answer, at-start) {
			return true
		}
	}
	return false
}

// Look for the result connective, skipping words in the premise like
// 人才 and 就业. A subject and a negative predicate can surround 才.
func resultBoundary(text string) int {
	for i, r := range text {
		switch r {
		case '才':
			if (strings.HasSuffix(text[:i], "人") && !strings.HasPrefix(text[i:], "才能")) || strings.HasPrefix(text[i:], "才华") {
				continue
			}
			return i
		case '就':
			if !strings.HasPrefix(text[i:], "就业") {
				return i
			}
		}
	}
	return -1
}

func necessaryResult(tail string) bool {
	result := strings.TrimLeft(tail, " ，,：:")
	if stop := strings.IndexAny(result, stanceClauseDelimiters); stop >= 0 {
		result = result[:stop]
	}
	i := resultBoundary(result)
	return i >= 0 && strings.HasPrefix(result[i:], "才") &&
		len(result[i:]) > len("才") && !containsAny(result[:i], stanceStanceVerbs)
}

// Bind the connective to the quoted premise. A prerequisite ("只有")
// does not promise that meeting it will be enough ("只要").
func conditionPreserved(marker, premise, answer string) bool {
	before, after, found := strings.Cut(answer, premise)
	if !found || premise == "" {
		return false
	}
	before = strings.TrimSpace(before)
	connective := ""
	for _, word := range stanceConditionalMarkers {
		if strings.HasSuffix(before, word) {
			connective = word
			break
		}
	}
	switch {
	case marker == "除非" || connective == "除非":
		return marker == connective
	case marker == "只要":
		return connective != "" && connective != "只有" && !necessaryResult(after)
	case marker == "只有":
		return connective == "只有" || (connective != "只要" && necessaryResult(after))
	default:
		return (connective != "" && connective != "只有") || necessaryResult(after)
	}
}

func dropsLeadingCondition(sentence []rune, answer string, at int) bool {
	first := clauseEnd(sentence, 0)
	premise := strings.TrimSpace(string(sentence[:first]))
	for _, marker := range stanceConditionalMarkers {
		rest, ok := strings.CutPrefix(premise, marker)
		if !ok {
			continue
		}
		if at <= first && !strings.Contains(answer, rest) {
			// Only split before a separately matched result. An intact
			// premise can itself contain 才 or 就, as in 人才 and 就业.
			split := resultBoundary(rest)
			if split > 0 && at >= utf8.RuneCountInString(marker+rest[:split]) {
				rest = rest[:split]
			}
		}
		// With no comma the answer may retain the entire phrase
		// starting after 只有, including the original 才 clause.
		if marker == "只有" && at <= first && necessaryResult(rest) && strings.Contains(answer, rest) {
			before, _, _ := strings.Cut(answer, rest)
			return strings.HasSuffix(before, "只要") || strings.HasSuffix(before, "除非")
		}
		return !conditionPreserved(marker, rest, answer)
	}
	// In "补齐人手，我才支持", do not turn 才 into a sufficient condition.
	if first < len(sentence) && at >= first && necessaryResult(string(sentence[first:])) {
		before, _, found := strings.Cut(answer, premise)
		return found && strings.HasSuffix(strings.TrimSpace(before), "只要")
	}
	return false
}

// The cited text can contain both a premise and a decision or an old
// position and a revision. Check the clause that supplied the shared words,
// even when the extractor quoted the entire sentence.
func losesContext(source, claim, anchor []rune, at, quoteStart, quoteEnd int) bool {
	if len(anchor) == 0 {
		return false
	}
	start := sentenceStart(source, at)
	end := sentenceEnd(source, at+len(anchor)-1)
	said, answer := string(source[start:end]), string(claim)
	if containsAny(string(anchor), stanceStanceVerbs) {
		if dropsCorrection(source, answer, at) {
			return true
		}
		// An explicit turn label owns the first-person statement after it.
		head := strings.TrimRight(strings.TrimSpace(string(source[start:clauseStart(source, at)])), "“「『")
		if label, ok := strings.CutSuffix(head, "："); ok && slices.Contains(stanceOtherSpeaker, label) && !strings.HasPrefix(answer, head) {
			return true
		}
	}
	if strings.TrimRight(answer, "。！!") == strings.TrimRight(said, "。！!") {
		return false
	}
	if utteranceQuestionAt(source, at, at+len(anchor)) && !containsAny(answer, stanceQuestionReportMarkers) {
		return true
	}
	if losesQuotationFrame(source, start, at, end) {
		return true
	}
	if containsAny(string(anchor), stanceStanceVerbs) && rejectsWording.MatchString(strings.TrimSpace(string(source[at+len(anchor):end]))) {
		return true
	}
	// Keep the actual prerequisite, not just a modal like 才. A claim may
	// move the condition or restate 如果…就… as …才….
	if dropsCondition(source[start:end], answer, at-start) {
		// The fragment must cover both halves, even when the longest
		// shared span only overlaps the premise.
		if source[end-1] == '。' {
			end--
		}
		if quoteStart > start || quoteEnd < end || !namesPrerequisite(said, answer) {
			return true
		}
	}
	if dropsStanceSubject(source, answer, anchor, at) {
		return true
	}
	return dropsAttribution(source, claim, anchor, at)
}

// AttributedClaim checks both the quote boundaries and the conclusion.
func AttributedClaim(speech, quote, claim string) bool {
	return QuoteSupported(speech, quote, claim) || orderedAdvice(speech, quote, claim)
}

func nextAnchor(text, anchor []rune, current int) int {
	n := indexRunes(text[current+1:], anchor)
	if n < 0 {
		return -1
	}
	return current + 1 + n
}
