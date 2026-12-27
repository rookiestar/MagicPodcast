package originallink

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

type Record struct {
	EpisodeID, PodcastID                      uint
	Podcast, Title, Feed, Before, Fingerprint string
	BeforeNull                                bool
	ReferenceShow                             string `json:",omitempty"`
	Decision
}
type Batch struct {
	PodcastID      uint
	Podcast, Feed  string
	Targets        []Target
	verified       map[uint]Decision
	referenceShows map[uint]string
}

func loadTarget(rows *sql.Rows) (Target, error) {
	var t Target
	var published sql.NullTime
	var address sql.NullString
	err := rows.Scan(&t.ID, &t.Input.GUID, &t.Title, &published, &t.Duration, &t.Audio, &address, &t.Input.Content)
	t.Published = published.Time
	t.Input.ExistingLink = address.String
	t.NullLink = !address.Valid
	return t, err
}

// Scope is shared by preview, live resolution and write-time checks.
const Eligible = "e.deleted_at IS NULL AND e.collection_only=0 AND p.deleted_at IS NULL AND p.is_subscribed=1"

// SQLite's one-argument trim ignores tabs, newlines and Unicode spaces.
// Use the same White_Space characters as strings.TrimSpace.
const blankLink = "trim(coalesce(e.link,''),char(9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,8232,8233,8239,8287,12288))=''"
const GapQuery = "SELECT e.podcast_id,e.id FROM episodes e JOIN podcasts p ON p.id=e.podcast_id WHERE " + Eligible + " AND " + blankLink
const columns = "e.id,coalesce(e.guid,''),e.title,e.published_date,coalesce(e.duration,0),coalesce(e.medium_url,''),e.link,coalesce(e.content,'')||char(10)||coalesce(e.show_notes,'')"

type reader interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func ReadBatch(db reader, id uint, ids map[uint]bool) (Batch, error) {
	b := Batch{PodcastID: id}
	if err := db.QueryRow("SELECT title,feed_url FROM podcasts WHERE id=? AND deleted_at IS NULL AND is_subscribed=1", id).Scan(&b.Podcast, &b.Feed); err != nil {
		return b, err
	}
	// Existing records only contribute their URLs to collision detection.
	rows, err := db.Query("SELECT "+columns+" FROM episodes e WHERE e.podcast_id=? AND e.deleted_at IS NULL AND e.collection_only=0 AND "+blankLink+" ORDER BY e.id", id)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := loadTarget(rows)
		if err != nil {
			return b, err
		}
		if ids != nil && !ids[t.ID] {
			continue
		}
		t.Input.Feed.FeedURL = b.Feed
		b.Targets = append(b.Targets, t)
	}
	if err := rows.Err(); err != nil {
		return b, err
	}
	if len(b.Targets) == 0 {
		return b, nil
	}
	links, err := db.Query("SELECT e.id,e.link FROM episodes e WHERE podcast_id=? AND deleted_at IS NULL AND NOT ("+blankLink+")", id)
	if err != nil {
		return b, err
	}
	defer links.Close()
	for links.Next() {
		var t Target
		if err := links.Scan(&t.ID, &t.Input.ExistingLink); err != nil {
			return b, err
		}
		b.Targets = append(b.Targets, t)
	}
	if err := links.Err(); err != nil {
		return b, err
	}
	return b, b.loadReferences(db)
}

func (b *Batch) loadReferences(db reader) error {
	// A collection adoption already verified the show and episode together.
	var present int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='episode_external_refs'").Scan(&present); err != nil || present == 0 {
		return err
	}
	rows, err := db.Query("SELECT r.episode_id,r.external_episode_id,r.external_podcast_id FROM episode_external_refs r JOIN episodes e ON e.id=r.episode_id AND e.podcast_id=r.podcast_id WHERE r.podcast_id=? AND r.source_platform='xiaoyuzhoufm' AND r.deleted_at IS NULL AND e.deleted_at IS NULL", b.PodcastID)
	if err != nil {
		return err
	}
	defer rows.Close()
	b.verified = map[uint]Decision{}
	b.referenceShows = map[uint]string{}
	show := ShowFor(b.Feed)
	for rows.Next() {
		var id uint
		var eid, pid string
		if err := rows.Scan(&id, &eid, &pid); err != nil {
			return err
		}
		page := "https://www.xiaoyuzhoufm.com/episode/" + eid
		if !xyzURL.MatchString(page) || !xyzURL.MatchString("https://www.xiaoyuzhoufm.com/episode/"+pid) {
			continue
		}
		if _, exists := b.verified[id]; exists || (show.XYZ != "" && show.XYZ != pid) {
			b.verified[id] = conflict("已核实的小宇宙归属存在冲突")
			continue
		}
		b.referenceShows[id] = pid
		b.verified[id] = Decision{Source: SourceXiaoyuzhou, URL: page, Reason: "已核对同播客清单单集引用"}
	}
	return rows.Err()
}

func ShowFor(feedURL string) Show {
	shows, err := VerifiedShows()
	if err == nil {
		for _, s := range shows {
			if s.Feed == feedURL {
				return s
			}
		}
	}
	return Show{Feed: feedURL}
}

// WithVerified skips network work for direct references and checkpointed pages.
func WithVerified(lookup Lookup, source Source, verified map[uint]Decision) Lookup {
	if len(verified) == 0 {
		return lookup
	}
	return func(ctx context.Context, s Source, targets []Target) Candidates {
		if s != source {
			return lookup(ctx, s, targets)
		}
		var remaining []Target
		for _, t := range targets {
			if _, ok := verified[t.ID]; !ok {
				remaining = append(remaining, t)
			}
		}
		result := Candidates{}
		if len(remaining) > 0 {
			result = lookup(ctx, s, remaining)
		}
		if result.ByID == nil {
			result.ByID = map[uint]Decision{}
		}
		maps.Copy(result.ByID, verified)
		return result
	}
}

// Snapshot records the identity and original value before any external requests.
func (b Batch) Snapshot() []Record {
	var rows []Record
	for _, t := range b.Targets {
		if strings.TrimSpace(t.Input.ExistingLink) != "" {
			continue
		}
		rows = append(rows, Record{EpisodeID: t.ID, PodcastID: b.PodcastID, Podcast: b.Podcast, Title: t.Title, Feed: b.Feed,
			Before: t.Input.ExistingLink, Fingerprint: t.Fingerprint(), BeforeNull: t.NullLink, ReferenceShow: b.referenceShows[t.ID], Decision: b.verified[t.ID]})
	}
	return rows
}

func (b Batch) Plan(ctx context.Context, lookup Lookup) []Record {
	lookup = WithVerified(lookup, SourceXiaoyuzhou, b.verified)
	choices := MatchBatch(ctx, b.Targets, lookup)
	rows := b.Snapshot()
	for i := range rows {
		r := &rows[i]
		r.Decision = choices[r.EpisodeID]
		if r.Source != SourceXiaoyuzhou {
			r.ReferenceShow = ""
		}
	}
	return rows
}

func (t Target) Fingerprint() string {
	t.Input.ExistingLink = ""
	t.NullLink = false
	data, _ := json.Marshal(t)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// SetLink rechecks the evidence inside the same transaction as the guarded change.
func SetLink(tx *sql.Tx, r Record, undo bool) (bool, error) {
	if r.URL == "" || !usableWebURL(r.URL) || strings.TrimSpace(r.Before) != "" || r.Reason == "" {
		return false, fmt.Errorf("无效候选 %d", r.EpisodeID)
	}
	rows, err := tx.Query("SELECT "+columns+" FROM episodes e JOIN podcasts p ON e.podcast_id=p.id WHERE "+Eligible+" AND e.id=? AND p.id=? AND p.feed_url=?", r.EpisodeID, r.PodcastID, r.Feed)
	if err != nil {
		return false, err
	}
	if !rows.Next() {
		rows.Close()
		return false, rows.Err()
	}
	t, err := loadTarget(rows)
	rows.Close()
	if err != nil {
		return false, err
	}
	t.Input.Feed.FeedURL = r.Feed
	old, next := r.Before, r.URL
	if undo {
		old, next = next, old
	}
	if t.NullLink != (!undo && r.BeforeNull) || t.Input.ExistingLink != old || t.Fingerprint() != r.Fingerprint {
		return false, nil
	}
	if !undo {
		if r.ReferenceShow != "" {
			var count, same int
			err := tx.QueryRow(`SELECT count(*), count(CASE WHEN external_podcast_id=? AND external_episode_id=? THEN 1 END)
    FROM episode_external_refs WHERE episode_id=? AND podcast_id=? AND source_platform='xiaoyuzhoufm' AND deleted_at IS NULL`,
				r.ReferenceShow, strings.TrimPrefix(r.URL, "https://www.xiaoyuzhoufm.com/episode/"), t.ID, r.PodcastID).Scan(&count, &same)
			if err != nil || count != 1 || same != 1 {
				return false, err
			}
		}
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM episodes WHERE link=? AND deleted_at IS NULL AND id<>?", next, t.ID).Scan(&count); err != nil {
			return false, err
		}
		if count != 0 {
			return false, nil
		}
	}
	var value any = next
	if undo && r.BeforeNull {
		value = nil
	}
	res, err := tx.Exec("UPDATE episodes SET link=? WHERE id=? AND coalesce(link,'')=? AND deleted_at IS NULL", value, t.ID, old)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
