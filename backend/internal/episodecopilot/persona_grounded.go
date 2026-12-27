package episodecopilot

import (
	"magicpodcast/internal/stance"
	"regexp"
	"strconv"
	"strings"
	"time"

	"magicpodcast/internal/contentsearch"
)

// personaWithheldNotice replaces a cited sentence the stance gate withholds,
// so the reader sees that part of the answer was held back rather than a
// silent gap.
const personaWithheldNotice = "（此处一句与所引原话立场不符，已略去。）"

func quoteStanceSupported(utterance, quote, claim string) bool {
	return stance.QuoteSupported(utterance, quote, claim)
}

func sentenceGroundedInSource(utterance, sentence string) bool {
	return stance.SentenceSupported(utterance, sentence)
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
	g.pending = append(g.pending, []rune(delta)...)
	var released strings.Builder
	for {
		cut := -1
		for i, r := range g.pending {
			if strings.ContainsRune(stance.SentenceDelimiters, r) {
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
			cut += len([]rune(trailing[0]))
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
