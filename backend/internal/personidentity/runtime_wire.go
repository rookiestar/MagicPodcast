package personidentity

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

//go:embed identity_output.json
var identityOutputSchema []byte

var compactIdentitySchema = func() json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, identityOutputSchema); err != nil {
		panic(fmt.Sprintf("invalid embedded person identity output schema: %v", err))
	}
	return buf.Bytes()
}()

// Unnamed row elements keep the model payload small. Their positions are
// fixed by the prompt. Segment IDs are preserved for evidence lookups.
func encodeIdentitySources(sources EpisodeSources) ([]byte, error) {
	overlaps := make(map[int]string)
	rows := make([][4]any, len(sources.Segments))
	for i, segment := range sources.Segments {
		if segment.OverlapSpeaker != "" {
			overlaps[segment.Order] = segment.OverlapSpeaker
		}
		rows[i] = [4]any{segment.Order, segment.SpeakerLabel, segment.StartMS, segment.Text}
	}
	return json.Marshal(struct {
		PodcastTitle         string
		PodcastAuthor        string
		PodcastDescription   string
		EpisodeTitle         string
		EpisodePublishedDate string
		ShowNotes            string
		Segments             [][4]any
		Overlaps             map[int]string `json:"Overlaps,omitempty"`
	}{
		sources.PodcastTitle, sources.PodcastAuthor, sources.PodcastDescription,
		sources.EpisodeTitle, sources.EpisodePublishedDate, sources.ShowNotes, rows, overlaps,
	})
}

type identityNameRef struct {
	Name     string `json:"name"`
	Evidence string `json:"evidence"`
}

type identityAnchorRef struct {
	Key      string `json:"key"`
	Kind     string `json:"kind"`
	Evidence string `json:"evidence"`
}

// The reference fields override the evidence fields of the same JSON name in
// the embedded proposals. Expanding the references recovers the same review
// contract without a second model call.
type identityPersonRef struct {
	identityProposal
	NameEvidence     string             `json:"name_evidence"`
	PresenceEvidence string             `json:"presence_evidence"`
	RoleEvidence     string             `json:"role_evidence"`
	SourceNames      []identityNameRef  `json:"source_names"`
	IdentityAnchor   *identityAnchorRef `json:"identity_anchor"`
}

type identityCandidateRef struct {
	proposedRelationCandidate
	Evidence        []string `json:"evidence"`
	CounterEvidence []string `json:"counter_evidence"`
}

type identitySpeakerRef struct {
	Speaker    string                 `json:"speaker_label"`
	Reason     string                 `json:"reason"`
	Candidates []identityCandidateRef `json:"candidates"`
}

type identityQuote struct {
	ID string `json:"id"`
	identityEvidence
}

type identityQuoteTable map[string]identityEvidence

func (quotes identityQuoteTable) resolve(ref string, optional bool) (identityEvidence, error) {
	if ref == "" && optional {
		return identityEvidence{}, nil
	}
	quote, ok := quotes[ref]
	if !ok {
		return identityEvidence{}, errors.New("invalid person identity evidence reference")
	}
	return quote, nil
}

func (quotes identityQuoteTable) resolveList(refs []string) ([]identityEvidence, error) {
	result := make([]identityEvidence, 0, len(refs))
	seen := make(map[identityEvidence]bool, len(refs))
	for _, ref := range refs {
		quote, err := quotes.resolve(ref, false)
		if err != nil {
			return nil, err
		}
		// Reusing one quote in a relationship does not count as corroboration.
		if !seen[quote] {
			result = append(result, quote)
			seen[quote] = true
		}
	}
	return result, nil
}

func (item identityPersonRef) expand(quotes identityQuoteTable) (identityProposal, error) {
	person := item.identityProposal
	// Only the relation validator may construct bindings from validated references.
	person.SpeechBindings = nil
	person.RoleConflicts = nil
	var err error
	if person.NameEvidence, err = quotes.resolve(item.NameEvidence, true); err != nil {
		return person, err
	}
	if person.PresenceEvidence, err = quotes.resolve(item.PresenceEvidence, true); err != nil {
		return person, err
	}
	if person.RoleEvidence, err = quotes.resolve(item.RoleEvidence, true); err != nil {
		return person, err
	}
	for _, name := range item.SourceNames {
		quote, err := quotes.resolve(name.Evidence, false)
		if err != nil {
			return person, err
		}
		person.SourceNames = append(person.SourceNames, identityNameEvidence{Name: name.Name, Evidence: quote})
	}
	if item.IdentityAnchor != nil {
		quote, err := quotes.resolve(item.IdentityAnchor.Evidence, false)
		if err != nil {
			return person, err
		}
		person.IdentityAnchor = identityAnchor{Key: item.IdentityAnchor.Key, Kind: item.IdentityAnchor.Kind, Evidence: quote}
	}
	return person, nil
}

func decodeCompactSpeakerResponse(raw json.RawMessage) (speakerResponse, error) {
	var wire struct {
		Quotes   []identityQuote      `json:"quotes"`
		People   []identityPersonRef  `json:"people"`
		Speakers []identitySpeakerRef `json:"speakers"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return speakerResponse{}, err
	}
	if wire.Quotes == nil || wire.People == nil || wire.Speakers == nil {
		return speakerResponse{}, errors.New("missing required person identity result arrays")
	}

	quotes := make(identityQuoteTable, len(wire.Quotes))
	for _, quote := range wire.Quotes {
		if len(quote.ID) < 2 || !strings.HasPrefix(quote.ID, "E") {
			return speakerResponse{}, errors.New("invalid person identity evidence ID")
		}
		if _, exists := quotes[quote.ID]; exists {
			return speakerResponse{}, errors.New("duplicate person identity evidence ID")
		}
		quotes[quote.ID] = quote.identityEvidence
	}

	response := speakerResponse{}
	for _, item := range wire.People {
		person, err := item.expand(quotes)
		if err != nil {
			return speakerResponse{}, err
		}
		response.People = append(response.People, person)
	}
	for _, item := range wire.Speakers {
		relation := proposedRelation{Speaker: item.Speaker, Reason: item.Reason}
		for _, ref := range item.Candidates {
			candidate := ref.proposedRelationCandidate
			var err error
			if candidate.Evidence, err = quotes.resolveList(ref.Evidence); err != nil {
				return speakerResponse{}, err
			}
			if candidate.CounterEvidence, err = quotes.resolveList(ref.CounterEvidence); err != nil {
				return speakerResponse{}, err
			}
			// An unnamed entry makes no identity claim. Keep the Speaker in the
			// review as evidence insufficient unless another candidate names them.
			if index := candidate.PersonIndex; index >= 0 && index < len(response.People) && strings.TrimSpace(response.People[index].Name) == "" {
				continue
			}
			relation.Candidates = append(relation.Candidates, candidate)
		}
		response.Speakers = append(response.Speakers, relation)
	}
	return response, nil
}
