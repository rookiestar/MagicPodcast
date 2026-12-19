package episodecopilot

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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

// personaWithheldNotice replaces a cited sentence the stance gate withholds,
// so the reader sees that part of the answer was held back rather than a
// silent gap.
const personaWithheldNotice = "（此处一句与所引原话立场不符，已略去。）"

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
	utteranceRunes, claimRunes := stanceRunes(utterance), stanceRunes(claim)
	for _, pair := range stanceAntonyms {
		for _, way := range [][2]string{{pair[0], pair[1]}, {pair[1], pair[0]}} {
			if strings.Contains(utterance, way[1]) || strings.Contains(claim, way[0]) {
				continue
			}
			said := indexRunes(utteranceRunes, stanceRunes(way[0]))
			restated := indexRunes(claimRunes, stanceRunes(way[1]))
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

// stanceVerbClauseAgrees reports whether some clause of the utterance states a
// stance verb of the sentence with the same polarity and time qualifier. It
// lets a paraphrase bind to the clause it actually restates ("以前赞成，现在
// 不赞成了") without letting negations in unrelated clauses cancel a reversal.
func stanceVerbClauseAgrees(utterance, sentence []rune) bool {
	for _, verb := range stanceStanceVerbs {
		verbRunes := stanceRunes(verb)
		at := indexRunes(sentence, verbRunes)
		if at < 0 {
			continue
		}
		sentenceNegations, sentenceTime := scanBack(sentence, at)
		for from := 0; from < len(utterance); {
			next := indexRunes(utterance[from:], verbRunes)
			if next < 0 {
				break
			}
			pos := from + next
			negations, timeMarker := scanBack(utterance, pos)
			if stanceNegatedAfter(utterance, pos+len(verbRunes)) {
				negations++
			}
			if negations%2 == sentenceNegations%2 && (timeMarker == "" || sentenceTime != "") {
				return true
			}
			from = pos + 1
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

var stanceSentenceDelimiters = "。！？\n；"

var stanceRhetoricalMarkers = []string{"难道", "岂", "怎么能", "怎能", "怎么可以", "岂能"}

var stanceQuestionReportMarkers = []string{"难道", "岂", "反问", "质问", "疑问", "能否", "是否", "吗", "呢", "怎么", "为什么"}

var stanceConditionalMarkers = []string{"如果", "假如", "要是", "只要", "只有", "除非", "一旦", "万一", "倘若", "若"}

var stanceConditionalKeep = []string{"如果", "假如", "要是", "只要", "只有", "除非", "一旦", "万一", "倘若", "才", "若"}

var stanceSpeechVerbs = []string{"说", "讲", "问道", "问", "答道", "答", "喊", "称", "表示", "提到", "谈到", "写道", "转述", "念", "追问", "反问", "解释"}

var stanceOtherSpeaker = []string{"主持人", "嘉宾", "来宾", "对方", "大家", "他", "她", "它"}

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
	headRunes := maskNonReportingPhrases(utterance[sentenceStart(utterance, quoteStart):quoteStart])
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

// maskNonReportingPhrases hides phrases that contain a speech verb but name no
// speaker. A phrase right after another speaker ("他就是说", "主持人的意思就是说")
// stays visible, so that report is still caught.
func maskNonReportingPhrases(head []rune) []rune {
	out := append([]rune(nil), head...)
	for _, phrase := range stanceNonReportingPhrases {
		p := stanceRunes(phrase)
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
func quoteStanceSupported(utterance, quote, claim string) bool {
	utterance, quote, claim = foldNegationWords(utterance), foldNegationWords(quote), foldNegationWords(claim)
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
	if firstPersonQualifiedTime(utterance, core, coreStart) &&
		!containsAny(string(claim), stanceTimeQualifiers) {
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
	clauseNegations := countNegations(string(utterance[clauseStart(utterance, coreStart):clauseEnd(utterance, coreStart)]))
	claimTotal := countNegations(string(claim)) % 2
	// Check that the conclusion has not promoted a negated neighbouring
	// clause to an affirmative even if the model quoted a different clause.
	for _, c := range strings.FieldsFunc(string(utterance), func(r rune) bool { return strings.ContainsRune("，,；。", r) }) {
		if countNegations(c)%2 == 0 {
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
func sentenceGroundedInSource(utterance, sentence string) bool {
	utterance, sentence = foldNegationWords(utterance), foldNegationWords(sentence)
	if stanceAntonymSwapped(utterance, sentence) {
		return false
	}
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
		if stanceNegatedAfter(utteranceRunes, at+len(core)) {
			utteranceNegations++
		}
		polarity := (sentenceNegations%2 == 0) == (utteranceNegations%2 == 0)
		if !polarity && sentenceNegations == 1 && utteranceNegations == 0 {
			polarity = repeatedQuestionModal(utteranceRunes, sentenceRunes, at, shared.start, len(core))
		}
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
	// The anchor bound to one clause, but a paraphrase may restate another
	// clause of the same utterance ("…以前赞成，现在不赞成了").
	return stanceVerbClauseAgrees(utteranceRunes, sentenceRunes)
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

var stanceTrailingCitation = regexp.MustCompile(`^[ \t]*\[库内 S\d+\]`)

const stanceCitationOpening = "[库内 S"

// citationMayFollow reports whether the text after a finished sentence could
// still grow into that sentence's trailing citation marker.
func citationMayFollow(rest []rune) bool {
	text := strings.TrimLeft(string(rest), " \t")
	if len(text) <= len(stanceCitationOpening) {
		return strings.HasPrefix(stanceCitationOpening, text)
	}
	return strings.HasPrefix(text, stanceCitationOpening) &&
		strings.Trim(text[len(stanceCitationOpening):], "0123456789") == ""
}

// personaStanceGate streams the answer sentence by sentence. A sentence that
// cites library evidence and contradicts that utterance — reversed polarity,
// fabricated numbers, a dropped time qualifier — is withheld before it ever
// reaches the reader, instead of being published and retracted later.
// Uncited sentences and labeled 【推演】 stay out of deterministic reach.
type personaStanceGate struct {
	finding *LibraryFinding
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
		// Keep closing quotation marks attached to the sentence, even
		// when the following citation is delivered in a later delta.
		for cut < len(g.pending) && strings.ContainsRune("”’」』\"", g.pending[cut]) {
			cut++
		}
		lineBreak := g.pending[cut-1] == '\n'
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
		// Models stream token by token: the marker for a sentence that ended
		// on 。 often arrives in a later delta. Hold the sentence until the
		// text after it can no longer become that marker. A line break ends
		// the sentence outright.
		if !lineBreak && citationMayFollow(g.pending[cut:]) {
			break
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

var publicationPrefix = regexp.MustCompile(`^\s*(?:在|于)?([0-9]{4})\s*年\s*([0-9]{1,2})\s*月\s*([0-9]{1,2})\s*日[，,、：:\s]`)

// Only a verified publication prefix is metadata. Numbers in the claim
// itself must still occur in the cited utterance.
func withoutPublicationPrefix(h contentsearch.Hit, s string) string {
	m := publicationPrefix.FindStringSubmatch(s)
	if len(m) == 0 {
		return s
	}
	d, err := time.Parse("2006年1月2日", m[1]+"年"+m[2]+"月"+m[3]+"日")
	if err == nil && d.Format("2006-01-02") == h.PublishedAt {
		return s[len(m[0]):]
	}
	return s
}

// An explicit publication label describes the episode, not a date the
// speaker claimed. Check it against each cited episode, independently of
// all numbers (including dates) in the assertion itself.
var publicationLabel = regexp.MustCompile(`^\s*【发布于([0-9]{4}-[0-9]{2}-[0-9]{2})】`)

func (g *personaStanceGate) verifySentence(sentence string) string {
	if strings.Contains(sentence, personaInferenceMark) {
		return sentence
	}
	bare := stanceCitationPattern.ReplaceAllString(sentence, "")
	label := publicationLabel.FindStringSubmatch(bare)
	if label != nil {
		bare = bare[len(label[0]):]
	}
	citations := stanceLibraryCitation.FindAllStringSubmatch(sentence, -1)
	for _, match := range citations {
		n, err := strconv.Atoi(match[1])
		if err != nil || n < 1 || n > len(g.hits) {
			continue
		}
		// Every cited utterance must support the sentence; one contradiction
		// withholds it even when another citation happens to agree.
		if (label != nil && label[1] != g.hits[n-1].PublishedAt) || !sentenceGroundedInSource(g.hits[n-1].Text, withoutPublicationPrefix(g.hits[n-1], bare)) {
			replacement := personaWithheldNotice
			// Never release the failed rewrite. An independently checked
			// preview can stand in for it only at its own dated citation.
			if f := g.finding; f != nil && f.Source == n && len(citations) == 1 &&
				label != nil && label[1] == g.hits[n-1].PublishedAt &&
				f.Text != "" && stripModelControlledLinks(f.Text) == f.Text &&
				sentenceGroundedInSource(g.hits[n-1].Text, f.Text) {
				g.finding = nil
				replacement = label[0] + f.Text + " " + match[0]
			}
			if strings.HasSuffix(sentence, "\n") {
				return replacement + "\n"
			}
			return replacement
		}
	}
	// Uncited sentences are outside deterministic reach and stay released.
	return sentence
}
