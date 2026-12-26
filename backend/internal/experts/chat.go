package experts

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"magicpodcast/internal/models"
)

var (
	ErrChatConflict    = errors.New("对话、结论或资料已变化，请刷新并重新预览")
	ErrChatUnavailable = errors.New("订阅对话暂不可用，本次未写入")
)

type ChatRequest struct {
	Action          string   `json:"action"`
	Question        string   `json:"question"`
	Mode            string   `json:"mode"`
	ThreadID        string   `json:"thread_id"`
	TurnIDs         []string `json:"turn_ids"`
	Topic           string   `json:"topic"`
	Text            string   `json:"text"`
	Conditions      string   `json:"conditions"`
	Operation       string   `json:"operation"`
	Attribution     string   `json:"attribution"`
	ConclusionID    string   `json:"conclusion_id"`
	Revision        uint     `json:"revision"`
	Token           string   `json:"token"`
	KeepConclusions *bool    `json:"keep_conclusions"`
}

type ChatWorkspace struct {
	Threads      []ChatThread     `json:"threads"`
	Conclusions  []ChatConclusion `json:"conclusions"`
	Preview      *ChatDraft       `json:"preview,omitempty"`
	ActiveThread string           `json:"active_thread,omitempty"`
	Notice       string           `json:"notice,omitempty"`
}
type ChatThread struct {
	ID    string     `json:"id"`
	Title string     `json:"title"`
	Turns []ChatTurn `json:"turns"`
}
type ChatTurn struct {
	Personal  bool         `json:"personal,omitempty"`
	ID        string       `json:"id"`
	Question  string       `json:"question"`
	Answer    string       `json:"answer"`
	Mode      string       `json:"mode"`
	Topic     string       `json:"topic,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
	Sources   []ChatSource `json:"sources"`
	Stale     bool         `json:"stale"`
}
type ChatConclusion struct {
	ID            string       `json:"id"`
	Topic         string       `json:"topic"`
	Text          string       `json:"text"`
	Conditions    string       `json:"conditions"`
	ThreadID      string       `json:"thread_id"`
	TurnIDs       []string     `json:"turn_ids"`
	Sources       []ChatSource `json:"sources"`
	Stale         bool         `json:"stale"`
	ConfirmedAt   time.Time    `json:"confirmed_at"`
	Revision      uint         `json:"revision"`
	OriginDeleted bool         `json:"origin_deleted"`
	Attribution   string       `json:"attribution"`
	Scope         uint         `json:"scope"`
}
type ChatDraft struct {
	ChatConclusion
	Token        string `json:"token"`
	PreviousText string `json:"previous_text"`
	Operation    string `json:"operation"`
}

// Private storage metadata is never returned to the browser. In particular a
// recalled personal answer is a pointer, not another copy of a deleted decision.
type chatState struct {
	ChatWorkspace
	History   map[string][]ChatConclusion
	Recalled  map[string]string
	Confirmed map[string]bool
}

func (w *chatState) thread(id string) *ChatThread {
	for i := range w.Threads {
		if w.Threads[i].ID == id {
			return &w.Threads[i]
		}
	}
	return nil
}
func (w *chatState) conclusion(id string) int {
	return slices.IndexFunc(w.Conclusions, func(c ChatConclusion) bool { return c.ID == id })
}

func (s *Service) chatScope(ctx Ctx, id uint) (uint, error) {
	// Both participants of a split/merge must re-evaluate prior personal notes.
	var rows []models.ExpertOperation
	if err := s.db.WithContext(ctx).Where("kind IN ? AND undone_at IS NULL", []string{models.ExpertOperationMergeExperts, models.ExpertOperationSplitAppearances}).Order("id DESC").Find(&rows).Error; err != nil {
		return 0, err
	}
	for _, row := range rows {
		var other struct {
			SourceID uint `json:"source_id"`
			TargetID uint `json:"target_id"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &other); err != nil {
			return 0, err
		}
		if row.ExpertID == id || other.SourceID == id || other.TargetID == id {
			return row.ID, nil
		}
	}
	return 0, nil
}

// A view is filtered at read time, without destroying the text a user actually
// confirmed or reintroducing stale answers into a later generation.
func (w *chatState) view(e chatEvidence, scope uint) ChatWorkspace {
	out := w.ChatWorkspace
	out.Conclusions = slices.Clone(w.Conclusions)
	out.Threads = slices.Clone(w.Threads)
	for i := range out.Conclusions {
		c := &out.Conclusions[i]
		c.Stale = c.Scope != scope || !e.current(c.Sources)
		if c.Stale {
			c.Sources = []ChatSource{}
			if c.Attribution == "expert" {
				c.Text = "原文已失效，请重新核对"
			}
		}
	}
	for i := range out.Threads {
		turns := slices.Clone(out.Threads[i].Turns)
		out.Threads[i].Turns = turns
		for j := range turns {
			turn := &turns[j]
			if key, ok := w.Recalled[turn.ID]; ok {
				turn.Stale = true
				for _, c := range out.Conclusions {
					if !c.Stale && key == revisionKey(c) {
						turn.Answer = personalAnswer(c)
						turn.Stale = false
						break
					}
				}
			}
			if turn.Stale || !e.current(turn.Sources) {
				turn.Stale = true
				turn.Answer = "依据或结论已变化，请重新提问。"
				turn.Sources = []ChatSource{}
			}
		}
	}
	if out.Preview != nil && (out.Preview.Scope != scope || !e.current(out.Preview.Sources)) {
		out.Preview = nil
		out.Notice = "预览依据已变化，请重新预览。"
	}
	return out
}

func (s *Service) Chat(ctx Ctx, owner string, id uint, r ChatRequest) (ChatWorkspace, error) {
	if owner == "" || id == 0 {
		return ChatWorkspace{}, ErrInvalidExpertRequest
	}
	var row models.ExpertChatWorkspace
	// SQL diagnostics must never include conversation bodies or draft tokens.
	db := s.db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	err := db.Where("owner=? AND expert_id=?", owner, id).Take(&row).Error
	w := chatState{ChatWorkspace: ChatWorkspace{Threads: []ChatThread{}, Conclusions: []ChatConclusion{}}, History: map[string][]ChatConclusion{}, Recalled: map[string]string{}, Confirmed: map[string]bool{}}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row.Owner = owner
		row.ExpertID = id
		if r.Action == "" {
			return w.ChatWorkspace, s.ensureExpert(id)
		}
	} else if err != nil {
		return ChatWorkspace{}, err
	} else if err = json.Unmarshal([]byte(row.Payload), &w); err != nil {
		return ChatWorkspace{}, err
	}
	scope, err := s.chatScope(ctx, id)
	if err != nil {
		return ChatWorkspace{}, err
	}
	e, err := s.chatEvidence(ctx, id, 0)
	if err != nil {
		return ChatWorkspace{}, err
	}
	if r.Action == "" || (r.Action == "confirm" && w.Confirmed[r.Token]) {
		return w.view(e, scope), nil
	}
	r.Question = strings.TrimSpace(r.Question)
	r.Topic = strings.TrimSpace(r.Topic)
	r.Text = strings.TrimSpace(r.Text)
	r.Conditions = strings.TrimSpace(r.Conditions)
	if len(r.Question) > 12000 || len(r.Text) > 24000 || len(r.Topic) > 600 || len(r.Conditions) > 6000 || len(r.TurnIDs) > 100 {
		return ChatWorkspace{}, ErrInvalidExpertRequest
	}
	switch r.Action {
	case "ask":
		w.Preview = nil
		if len(r.TurnIDs) != 0 || r.Operation != "" || r.Revision != 0 || r.ConclusionID != "" || r.Text != "" || r.Conditions != "" {
			return ChatWorkspace{}, ErrInvalidExpertRequest
		}
		err = s.ask(ctx, id, &w, e, scope, r)
	case "preview":
		err = s.preview(ctx, id, &w, e, scope, r)
	case "confirm", "cancel":
		p := w.Preview
		if p == nil || p.Token != r.Token || r.Token == "" || r.ConclusionID != "" || r.Revision != 0 || r.Text != "" || r.Topic != "" || r.Conditions != "" || r.Attribution != "" || r.Operation != "" || len(r.TurnIDs) > 0 || r.Question != "" || r.ThreadID != "" && r.ThreadID != p.ThreadID {
			return ChatWorkspace{}, ErrChatConflict
		}
		if r.Action == "confirm" {
			if p.Scope != scope || !e.current(p.Sources) {
				return ChatWorkspace{}, ErrChatConflict
			}
			err = w.confirm(p, s.now().UTC())
		}
		w.Preview = nil
	case "delete_conclusion", "undo":
		w.Preview = nil
		err = w.removeConclusion(r)
	case "delete_thread":
		w.Preview = nil
		err = w.deleteThread(r)
	default:
		return ChatWorkspace{}, ErrInvalidExpertRequest
	}
	if err != nil {
		return ChatWorkspace{}, err
	}
	// Generation runs outside SQLite. Recheck all references before making a
	// model result or a confirmed draft visible. One conditional write wins.
	if r.Action == "ask" || r.Action == "preview" || r.Action == "confirm" {
		fresh, err := s.chatEvidence(ctx, id, 0)
		if err != nil {
			return ChatWorkspace{}, err
		}
		current, err := s.chatScope(ctx, id)
		if err != nil {
			return ChatWorkspace{}, err
		}
		if scope != current || w.Preview != nil && !fresh.current(w.Preview.Sources) {
			return ChatWorkspace{}, ErrChatConflict
		}
		if r.Action == "confirm" && !fresh.current(w.Conclusions[0].Sources) {
			return ChatWorkspace{}, ErrChatConflict
		}
		e = fresh
	}
	out := w.view(e, scope)
	w.Notice = ""
	w.ActiveThread = ""
	payload, err := json.Marshal(w)
	if err != nil {
		return ChatWorkspace{}, err
	}
	row.Payload = string(payload)
	err = db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&models.Expert{}).Where("id=?", id).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return ErrExpertNotFound
		}
		var result *gorm.DB
		if row.Version == 0 {
			row.Version = 1
			result = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		} else {
			result = tx.Model(&models.ExpertChatWorkspace{}).Where("owner=? AND expert_id=? AND version=?", owner, id, row.Version).Updates(map[string]any{"payload": row.Payload, "version": row.Version + 1})
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrChatConflict
		}
		return nil
	})
	if err != nil {
		return ChatWorkspace{}, err
	}
	return out, nil
}

func revisionKey(c ChatConclusion) string { return fmt.Sprintf("%s/%d", c.ID, c.Revision) }
