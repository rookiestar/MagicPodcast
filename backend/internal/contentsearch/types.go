package contentsearch

import (
	"context"
	"errors"
	"time"
)

var (
	ErrInvalidRequest = errors.New("invalid content search request")
	ErrStaleDocument  = errors.New("content search document is superseded")
	ErrSearchFailed   = errors.New("content search failed")

	// Comparison follow-up failures carry distinct causes: the reader must be
	// able to tell an oversized or malformed request from a busy or timed-out
	// local ranker instead of one generic "unavailable".
	ErrComparisonOversized  = errors.New("comparison request exceeds the local size limit")
	ErrComparisonInvalid    = errors.New("comparison request was malformed")
	ErrComparisonIncomplete = errors.New("comparison passages are no longer current")
	ErrRankerBusy           = errors.New("local ranker busy or timed out")
)

const (
	SourceTranscript = "transcript"
	SourceShowNotes  = "show_notes"

	CoverageIndexNotReady  = "index_not_ready"
	CoverageTruncated      = "truncated"
	CoverageComplete       = "complete"
	CoverageMiss           = "miss"
	CoverageExecutionError = "execution_error"

	maxLimit     = 50
	defaultLimit = 8
)

type Scope struct {
	EpisodeIDs []uint
}

type Filter struct {
	PersonID   *uint
	EpisodeID  *uint
	SourceKind string
}

type Request struct {
	Preview         func(Hit, Coverage) error
	Mode            RetrievalMode
	CompareEpisodes bool
	AnchorEpisodeID uint
	Query           string
	// QueryContext carries the reader's selected span separately from the
	// question: retrieval may merge them, but ranking and any model prompt
	// must keep each in its own space so a long selection cannot crowd out
	// candidate passages.
	QueryContext string
	Scope        Scope
	Filter       Filter
	Limit        int
}

type Hit struct {
	ExpertID          uint   `json:"expert_id,omitempty"`
	EpisodeTitle      string `json:"episode_title"`
	PodcastTitle      string `json:"podcast_title"`
	EpisodeID         uint   `json:"episode_id"`
	SourceKind        string `json:"source_kind"`
	SourceVersion     string `json:"source_version"`
	FragmentOrder     int    `json:"fragment_order"`
	StartMS           int64  `json:"start_ms"`
	Text              string `json:"text"`
	ContextBefore     string `json:"context_before"`
	ContextAfter      string `json:"context_after"`
	PersonID          *uint  `json:"person_id,omitempty"`
	AttributionStatus string `json:"attribution_status,omitempty"`
	PublishedAt       string `json:"published_at"`
}

type Coverage struct {
	CanRefineComparison bool   `json:"-"`
	Comparison          string `json:"comparison,omitempty"`
	aliases             map[string][]string
	rerankerReady       bool
	SemanticFailure     string `json:"semantic_failure,omitempty"`
	Reranking           string `json:"reranking,omitempty"`
	Semantic            string `json:"semantic,omitempty"`
	Complete            bool   `json:"complete"`
	Truncated           bool   `json:"truncated"`
	CandidatesExamined  int    `json:"candidates_examined,omitempty"`
	CandidatesSelected  int    `json:"candidates_selected,omitempty"`
	Reason              string `json:"reason"`
	MissingEpisodes     []uint `json:"missing_episodes,omitempty"`
}

type Result struct {
	Hits     []Hit    `json:"hits"`
	Coverage Coverage `json:"coverage"`
}

type FragmentInput struct {
	Order             int
	StartMS           int64
	Text              string
	PersonID          *uint
	AttributionStatus string
}

// AttributionVersion identifies the facts read for an identity-aware index
// replacement. PublishedRevision also changes when an in-flight request commits.
type AttributionVersion struct {
	Revision          uint
	PublishedRevision uint
}

type EpisodeDocument struct {
	AttributionVersion *AttributionVersion
	EpisodeID          uint
	PublishedAt        time.Time
	ShowNotes          string
	SourceKind         string
	SourceVersion      string
	Fragments          []FragmentInput
	Complete           bool
	IncompleteReason   string
}

type Module interface {
	Search(context.Context, Request) (Result, error)
	ReplaceEpisode(context.Context, EpisodeDocument) error
	RemoveEpisode(context.Context, uint) error
}
