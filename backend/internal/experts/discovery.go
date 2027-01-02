package experts

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	pi "magicpodcast/internal/personidentity"
)

const (
	defaultDiscoveryLimit = 12
	maxDiscoveryLimit     = 50
)

type DiscoveryQuery struct {
	ListTags    bool     `json:"list_tags,omitempty"`
	Tags        []uint   `json:"tags,omitempty"`
	GroupPeople bool     `json:"group_people,omitempty"`
	PersonID    uint     `json:"person_id,omitempty"`
	ExpertID    uint     `json:"expert_id"`
	Aliases     []string `json:"aliases,omitempty"`
	Mode        string   `json:"mode"`
	Detail      string   `json:"detail,omitempty"`
	Limit       int      `json:"limit,omitempty"`
	SkipTotal   bool     `json:"skip_total,omitempty"`
	Query       string   `json:"query"`
	PodcastTags []uint   `json:"podcast_tags"`
	EpisodeTags []uint   `json:"episode_tags"`
	Episodes    []uint   `json:"episodes"`
	From        string   `json:"from"`
	Until       string   `json:"until"`
	Transcript  string   `json:"transcript"`
	Confirmed   string   `json:"confirmed"`
	Offset      int      `json:"offset"`
}

type DiscoveryEpisode struct {
	Cover       string          `json:"cover,omitempty"`
	CoverURL    string          `json:"cover_url,omitempty"`
	Tags        []string        `gorm:"-" json:"tags,omitempty"`
	TagSources  map[uint]string `gorm:"-" json:"tag_sources,omitempty"`
	MatchID     uint            `json:"match_id,omitempty"`
	Appearances int             `json:"appearances,omitempty"`
	ID          uint            `json:"id"`
	PodcastID   uint            `json:"podcast_id,omitempty"`
	Title       string          `json:"title"`
	Podcast     string          `json:"podcast"`
	Date        string          `json:"date"`
	Transcript  bool            `json:"transcript"`
	People      []SeedPreview   `gorm:"-" json:"people"`
	Notes       string          `json:"notes,omitempty"`
	Hit         string          `json:"hit,omitempty"`
	Speaker     uint            `gorm:"-" json:"speaker,omitempty"`
	Position    int64           `json:"position"`
	Fragment    int             `json:"fragment"`
	Source      string          `json:"source,omitempty"`
}

type DiscoveryResults struct {
	AvailableTags *[]uint            `json:"available_tags,omitempty"`
	Items         []DiscoveryEpisode `json:"items"`
	Total         int64              `json:"total"`
	TotalKnown    bool               `json:"total_known"`
	HasMore       bool               `json:"has_more"`
}

type peopleSummarySource interface {
	ListEpisodesPeopleSummary(ctx Ctx, episodeIDs []uint) (map[uint]pi.EpisodePeopleSummary, error)
}

type hitSpeakerResolver interface {
	ConfirmedHitSpeakers(ctx Ctx, hits []pi.FragmentSpeakerQuery) (map[uint]uint, error)
}

const hasPerson = `EXISTS (SELECT 1 FROM episode_appearances a JOIN people n ON n.id=a.person_id WHERE ` + confirmedAppearance
const confirmedAppearance = `a.episode_id=e.id AND a.status='confirmed' AND a.source_version='artifact-'||v.id
AND EXISTS (SELECT 1 FROM person_user_confirmations c WHERE c.episode_id=e.id AND c.kind='person_name' AND c.person_id=n.id)
AND NOT EXISTS (SELECT 1 FROM person_appearance_overrides o
WHERE o.episode_id=e.id AND o.person_id=n.id AND o.excluded=1)`

const confirmedCandidateSubquery = `SELECT DISTINCT a.episode_id
FROM episode_appearances a
JOIN episode_artifact_sets v2 ON v2.episode_id=a.episode_id AND v2.is_current=1 AND length(v2.transcript_sha256)=64
JOIN people n ON n.id=a.person_id
WHERE a.status='confirmed' AND a.source_version='artifact-'||v2.id
AND EXISTS (SELECT 1 FROM person_user_confirmations c WHERE c.episode_id=a.episode_id AND c.kind='person_name' AND c.person_id=n.id)
AND NOT EXISTS (SELECT 1 FROM person_appearance_overrides o WHERE o.episode_id=a.episode_id AND o.person_id=n.id AND o.excluded=1)`

const currentFragment = `FROM content_search_fragments f WHERE f.episode_id=e.id AND f.current=1 AND f.source_kind='transcript'
 AND f.source_version='artifact-'||v.id AND length(trim(f.text))>0 AND instr(lower(f.text),lower(?))>0`

func validateDiscoveryQuery(q DiscoveryQuery) (int, string, error) {
	if q.From != "" && q.Until != "" && q.From > q.Until {
		return 0, "", ErrInvalidExpertRequest
	}
	if q.Offset < 0 || q.Limit < 0 || q.Limit > maxDiscoveryLimit || len(q.Aliases) > 100 || len(q.Episodes) > 500 || len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) > 100 || len([]rune(q.Query)) > 200 {
		return 0, "", ErrInvalidExpertRequest
	}
	for _, alias := range q.Aliases {
		if len([]rune(alias)) > 200 {
			return 0, "", ErrInvalidExpertRequest
		}
	}
	for _, date := range []string{q.From, q.Until} {
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return 0, "", ErrInvalidExpertRequest
			}
		}
	}
	switch q.Transcript {
	case "yes", "no", "":
	default:
		return 0, "", ErrInvalidExpertRequest
	}
	switch q.Confirmed {
	case "yes", "no", "":
	default:
		return 0, "", ErrInvalidExpertRequest
	}
	detail := q.Detail
	switch detail {
	case "", "full", "summary":
	default:
		return 0, "", ErrInvalidExpertRequest
	}
	if (q.GroupPeople || q.PersonID != 0) && (q.Mode != "person" || len(q.Episodes) > 0 || (q.GroupPeople && q.PersonID != 0)) {
		return 0, "", ErrInvalidExpertRequest
	}
	switch q.Mode {
	case "person", "episode":
	case "content":
		if strings.TrimSpace(q.Query) == "" && len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) == 0 {
			return 0, "", fmt.Errorf("%w: 请输入内容关键词", ErrInvalidExpertRequest)
		}
	default:
		return 0, "", ErrInvalidExpertRequest
	}
	limit := q.Limit
	if limit == 0 || (detail == "summary" && limit > defaultDiscoveryLimit) {
		limit = defaultDiscoveryLimit
	}
	return limit, detail, nil
}

func discoveryScope(db *gorm.DB, q DiscoveryQuery) (*gorm.DB, bool, error) {
	term := strings.TrimSpace(q.Query)
	personGroupedOrID := q.Mode == "person" && (q.GroupPeople || q.PersonID != 0)
	personNarrowed := q.Mode == "person" && !personGroupedOrID &&
		!(len(q.Episodes) > 0 || (term == "" && (q.Confirmed == "no" || q.Transcript == "no" || len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) > 0)))
	if ((personNarrowed || personGroupedOrID) && (q.Transcript == "no" || q.Confirmed == "no")) ||
		(q.Transcript == "no" && q.Confirmed == "yes") {
		return nil, true, nil
	}

	needsTranscript := q.Transcript == "yes" || q.Confirmed == "yes" || personNarrowed || personGroupedOrID
	artifactJoin := "LEFT JOIN episode_artifact_sets v ON v.episode_id=e.id AND v.is_current=1 AND length(v.transcript_sha256)=64"
	if needsTranscript {
		artifactJoin = "JOIN episode_artifact_sets v ON v.episode_id=e.id AND v.is_current=1 AND length(v.transcript_sha256)=64"
	}
	base := db.Table("episodes e").
		Joins("JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL").
		Joins(artifactJoin).
		Where("e.deleted_at IS NULL")

	if len(q.Episodes) > 0 {
		base = base.Where("e.id IN ?", q.Episodes)
	}
	for _, id := range q.Tags {
		base = base.Where(`(EXISTS (SELECT 1 FROM podcasts_tags t WHERE t.podcast_id=e.podcast_id AND t.tag_id=?)
 OR EXISTS (SELECT 1 FROM episodes_tags t WHERE t.episode_id=e.id AND t.tag_id=?))`, id, id)
	}
	for _, id := range q.PodcastTags {
		base = base.Where("EXISTS (SELECT 1 FROM podcasts_tags t WHERE t.podcast_id=e.podcast_id AND t.tag_id=?)", id)
	}
	for _, id := range q.EpisodeTags {
		base = base.Where("EXISTS (SELECT 1 FROM episodes_tags t WHERE t.episode_id=e.id AND t.tag_id=?)", id)
	}
	if q.From != "" {
		base = base.Where("date(e.published_date)>=?", q.From)
	}
	if q.Until != "" {
		base = base.Where("date(e.published_date)<=?", q.Until)
	}
	if q.Transcript == "no" {
		base = base.Where("v.id IS NULL")
	}
	if q.Confirmed == "no" {
		base = base.Where("NOT " + hasPerson + ")")
	}

	buildNameMatches := func() (string, []any) {
		var matches []string
		var args []any
		for _, name := range append([]string{term}, q.Aliases...) {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			matches = append(matches, `(instr(lower(n.display_name),lower(?))>0 OR EXISTS
 (SELECT 1 FROM person_aliases l WHERE l.person_id=n.id AND instr(lower(l.alias),lower(?))>0))`)
			args = append(args, name, name)
		}
		if len(matches) == 0 {
			return "", nil
		}
		return "(" + strings.Join(matches, " OR ") + ")", args
	}

	switch {
	case personGroupedOrID:
		base = base.Joins("JOIN episode_appearances a ON a.episode_id=e.id JOIN people n ON n.id=a.person_id").Where(confirmedAppearance)
		if q.PersonID != 0 {
			base = base.Where("n.id=?", q.PersonID)
		}
		if term != "" {
			if match, args := buildNameMatches(); match != "" {
				base = base.Where(match, args...)
			}
		}
	case personNarrowed:
		if term == "" {
			base = base.Where("e.id IN (" + confirmedCandidateSubquery + ")")
		} else if match, args := buildNameMatches(); match != "" {
			base = base.Where("e.id IN ("+confirmedCandidateSubquery+" AND "+match+")", args...)
		}
	case q.Confirmed == "yes":
		base = base.Where("e.id IN (" + confirmedCandidateSubquery + ")")
	}

	switch q.Mode {
	case "episode":
		if term != "" {
			base = base.Where("instr(lower(e.title),lower(?))>0 OR instr(lower(p.title),lower(?))>0", term, term)
		}
	case "content":
		base = base.Where("(length(trim(e.show_notes))>0 AND instr(lower(e.show_notes),lower(?))>0) OR EXISTS (SELECT 1 "+currentFragment+")", term, term)
	}
	return base, false, nil
}

func personTermMatches(person pi.PersonView, terms []string) bool {
	for _, name := range append([]string{person.DisplayName}, person.Aliases...) {
		for _, term := range terms {
			if term = strings.ToLower(strings.TrimSpace(term)); term != "" && strings.Contains(strings.ToLower(name), term) {
				return true
			}
		}
	}
	return false
}

func (s *Service) loadAvailableTags(ctx Ctx) (*[]uint, error) {
	// 标签选择独立于当前筛选条件，清空查询后仍可找到两种来源。
	// 使用 CROSS JOIN 从关联小表驱动，避免在无统计信息时扫全量 episodes 表。
	ids := []uint{}
	err := s.db.WithContext(ctx).Raw(`SELECT DISTINCT tag_id FROM podcasts_tags pt CROSS JOIN podcasts p ON p.id=pt.podcast_id AND p.deleted_at IS NULL
 WHERE EXISTS (SELECT 1 FROM episodes e WHERE e.podcast_id=p.id AND e.deleted_at IS NULL)
 UNION SELECT t.tag_id FROM episodes_tags t CROSS JOIN episodes e ON e.id=t.episode_id AND e.deleted_at IS NULL
 CROSS JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL`).Scan(&ids).Error
	if err != nil {
		return nil, err
	}
	return &ids, nil
}

func (s *Service) Discover(ctx Ctx, q DiscoveryQuery) (DiscoveryResults, error) {
	result := DiscoveryResults{Items: []DiscoveryEpisode{}}
	limit, detail, err := validateDiscoveryQuery(q)
	if err != nil {
		return result, err
	}
	base, empty, err := discoveryScope(s.db.WithContext(ctx), q)
	if err != nil {
		return result, err
	}
	if empty {
		result.Total = 0
		result.TotalKnown = true
		if q.ListTags {
			tags, err := s.loadAvailableTags(ctx)
			if err != nil {
				return result, err
			}
			result.AvailableTags = tags
		}
		return result, nil
	}

	selection := `e.id, e.podcast_id, e.title, p.title as podcast,
 coalesce(nullif(e.image_url,''), nullif(p.custom_cover_url,''), p.cover_url, '') as cover,
 coalesce(nullif(e.image_url,''), nullif(p.custom_cover_url,''), p.cover_url, '') as cover_url,
 coalesce(nullif(date(e.published_date),'0001-01-01'),'') as date,
 v.id IS NOT NULL as transcript,
 coalesce('artifact-'||v.id, '') as source`
	var args []any
	term := strings.TrimSpace(q.Query)
	if q.Mode == "content" {
		selection += `, coalesce((SELECT substr(f.text,max(1,instr(lower(f.text),lower(?))-35),100) ` + currentFragment + ` ORDER BY f.fragment_order LIMIT 1),'') as hit,
 coalesce((SELECT f.start_ms ` + currentFragment + ` ORDER BY f.fragment_order LIMIT 1),-1) as position,
 coalesce((SELECT f.fragment_order ` + currentFragment + ` ORDER BY f.fragment_order LIMIT 1),-1) as fragment,
 CASE WHEN instr(lower(e.show_notes),lower(?))>0 THEN substr(e.show_notes,max(1,instr(lower(e.show_notes),lower(?))-35),100) ELSE '' END as notes`
		args = []any{term, term, term, term, term, term}
	}

	// 以当前有效人物编号分组，先确定全范围集数与最近一集，再按身份翻页。
	order := "e.published_date DESC,e.id DESC"
	if q.GroupPeople {
		ranked := base.Select(selection+`,n.id as match_id,
   count(*) over(partition by n.id) as appearances,
   row_number() over(partition by n.id order by `+order+`) as seq, e.published_date as published`, args...)
		base = s.db.WithContext(ctx).Table("(?) ranked", ranked).Where("seq=1")
		selection = "*"
		args = nil
		order = "published DESC,id DESC,match_id"
	}

	var fetched []DiscoveryEpisode
	if err := base.Session(&gorm.Session{}).
		Select(selection, args...).
		Order(order).
		Limit(limit + 1).
		Offset(q.Offset).
		Scan(&fetched).Error; err != nil {
		return result, err
	}

	hasMore := len(fetched) > limit
	rows := fetched
	if hasMore {
		rows = fetched[:limit]
	}
	result.HasMore = hasMore

	switch {
	case !hasMore && (q.Offset == 0 || len(rows) > 0):
		result.Total = int64(q.Offset + len(rows))
		result.TotalKnown = true
	case q.SkipTotal:
		result.Total = -1
		result.TotalKnown = false
	default:
		if err := base.Session(&gorm.Session{}).Count(&result.Total).Error; err != nil {
			return result, err
		}
		result.TotalKnown = true
	}

	if q.Mode == "episode" || len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) > 0 {
		if err := s.discoveryTags(ctx, rows); err != nil {
			return result, err
		}
	}

	if detail == "summary" {
		if err := s.populateDiscoverySummaries(ctx, q, term, rows); err != nil {
			return result, err
		}
		for _, row := range rows {
			if row.MatchID != 0 && len(row.People) == 0 {
				continue
			}
			result.Items = append(result.Items, row)
		}
		if q.ListTags {
			tags, err := s.loadAvailableTags(ctx)
			if err != nil {
				return result, err
			}
			result.AvailableTags = tags
		}
		return result, nil
	}

	loadedViews := make(map[uint]pi.EpisodePeople, len(rows))
	var seeds []AppearanceSeed
	seenSeed := make(map[string]bool, len(rows))
	for i := range rows {
		row := &rows[i]
		if !row.Transcript {
			continue
		}
		view, loaded := loadedViews[row.ID]
		if !loaded {
			var err error
			view, err = s.people.ListEpisodePeople(ctx, row.ID)
			if err != nil {
				return result, err
			}
			loadedViews[row.ID] = view
		}
		if row.Hit != "" && row.Source == view.SourceVersion {
			for _, a := range view.Attributions {
				if a.FragmentOrder == row.Fragment && a.SourceKind == pi.SourceTranscript && a.SourceVersion == row.Source &&
					a.UserConfirmed && a.Status == pi.StatusConfirmed && a.PersonID != nil && strings.Contains(a.Text, row.Hit) {
					row.Speaker = *a.PersonID
					break
				}
			}
		}
		for _, person := range view.People {
			if person.Status != pi.StatusConfirmed || (row.MatchID != 0 && row.MatchID != person.ID) || (q.PersonID != 0 && person.ID != q.PersonID) {
				continue
			}
			if q.Mode == "person" && term != "" && len(q.Episodes) == 0 && row.MatchID == 0 && q.PersonID == 0 && !personTermMatches(person, append([]string{term}, q.Aliases...)) {
				continue
			}
			key := pairKey(row.ID, person.ID)
			if seenSeed[key] {
				continue
			}
			seenSeed[key] = true
			seeds = append(seeds, AppearanceSeed{EpisodeID: row.ID, PersonID: person.ID})
		}
	}
	previews, err := s.previewSelectionsWithViews(ctx, seeds, q.ExpertID, false, loadedViews)
	if err != nil {
		return result, err
	}
	participants := map[uint][]SeedPreview{}
	for _, preview := range previews {
		if preview.OK || preview.Reason == "rejected" {
			participants[preview.EpisodeID] = append(participants[preview.EpisodeID], preview)
		}
	}
	for _, row := range rows {
		for _, person := range participants[row.ID] {
			if row.MatchID == 0 || row.MatchID == person.PersonID {
				row.People = append(row.People, person)
			}
		}
		if row.MatchID != 0 && len(row.People) == 0 {
			continue
		}
		result.Items = append(result.Items, row)
	}
	if q.ListTags {
		tags, err := s.loadAvailableTags(ctx)
		if err != nil {
			return result, err
		}
		result.AvailableTags = tags
	}
	return result, nil
}

func (s *Service) populateDiscoverySummaries(ctx Ctx, q DiscoveryQuery, term string, rows []DiscoveryEpisode) error {
	transcriptIDs := make([]uint, 0, len(rows))
	seenEp := make(map[uint]bool, len(rows))
	for i := range rows {
		if rows[i].Transcript && !seenEp[rows[i].ID] {
			seenEp[rows[i].ID] = true
			transcriptIDs = append(transcriptIDs, rows[i].ID)
		}
	}
	if len(transcriptIDs) == 0 {
		return nil
	}

	summaries := make(map[uint]pi.EpisodePeopleSummary, len(transcriptIDs))
	var fallbackViews map[uint]pi.EpisodePeople
	if summarizer, ok := s.people.(peopleSummarySource); ok {
		var err error
		summaries, err = summarizer.ListEpisodesPeopleSummary(ctx, transcriptIDs)
		if err != nil {
			return err
		}
	} else {
		fallbackViews = make(map[uint]pi.EpisodePeople, len(transcriptIDs))
		for _, epID := range transcriptIDs {
			view, err := s.people.ListEpisodePeople(ctx, epID)
			if err != nil {
				return err
			}
			fallbackViews[epID] = view
			summaries[epID] = pi.EpisodePeopleSummary{
				EpisodeID:      view.EpisodeID,
				SourceVersion:  view.SourceVersion,
				People:         view.People,
				ExcludedPeople: view.ExcludedPeople,
			}
		}
	}

	if q.Mode == "content" {
		var hits []pi.FragmentSpeakerQuery
		for i := range rows {
			row := &rows[i]
			summary, ok := summaries[row.ID]
			if !ok || row.Hit == "" || row.Source == "" || row.Source != summary.SourceVersion {
				continue
			}
			if fallbackViews != nil {
				view := fallbackViews[row.ID]
				for _, a := range view.Attributions {
					if a.FragmentOrder == row.Fragment && a.SourceKind == pi.SourceTranscript && a.SourceVersion == row.Source &&
						a.UserConfirmed && a.Status == pi.StatusConfirmed && a.PersonID != nil && strings.Contains(a.Text, row.Hit) {
						row.Speaker = *a.PersonID
						break
					}
				}
			} else {
				hits = append(hits, pi.FragmentSpeakerQuery{
					EpisodeID:     row.ID,
					SourceVersion: row.Source,
					FragmentOrder: row.Fragment,
					Hit:           row.Hit,
				})
			}
		}
		if len(hits) > 0 {
			if resolver, ok := s.people.(hitSpeakerResolver); ok {
				speakers, err := resolver.ConfirmedHitSpeakers(ctx, hits)
				if err != nil {
					return err
				}
				for i := range rows {
					if speaker, found := speakers[rows[i].ID]; found {
						rows[i].Speaker = speaker
					}
				}
			}
		}
	}

	var seeds []AppearanceSeed
	seenSeed := make(map[string]bool, len(rows))
	previews := make([]SeedPreview, 0)
	for i := range rows {
		row := &rows[i]
		if !row.Transcript {
			continue
		}
		summary, ok := summaries[row.ID]
		if !ok {
			continue
		}
		if row.Source != "" && summary.SourceVersion != row.Source {
			return ErrSourcesChanged
		}
		row.Source = summary.SourceVersion
		excluded := make(map[uint]bool, len(summary.ExcludedPeople))
		for _, ex := range summary.ExcludedPeople {
			excluded[ex.ID] = true
		}
		for _, person := range summary.People {
			if person.Status != pi.StatusConfirmed || excluded[person.ID] ||
				(row.MatchID != 0 && row.MatchID != person.ID) ||
				(q.PersonID != 0 && person.ID != q.PersonID) {
				continue
			}
			if q.Mode == "person" && term != "" && len(q.Episodes) == 0 && row.MatchID == 0 && q.PersonID == 0 &&
				!personTermMatches(person, append([]string{term}, q.Aliases...)) {
				continue
			}
			key := pairKey(row.ID, person.ID)
			if seenSeed[key] {
				continue
			}
			seenSeed[key] = true
			seeds = append(seeds, AppearanceSeed{EpisodeID: row.ID, PersonID: person.ID})
			previews = append(previews, SeedPreview{
				EpisodeID:         row.ID,
				PersonID:          person.ID,
				SourceVersion:     summary.SourceVersion,
				SamplesDeferred:   true,
				EpisodeTitle:      row.Title,
				PodcastTitle:      row.Podcast,
				PublishedAt:       row.Date,
				PersonName:        person.DisplayName,
				Aliases:           person.Aliases,
				Role:              person.Role,
				IdentityConfirmed: person.EvidenceKind == "user_confirmation",
				IdentityNote:      person.IdentityNote,
				OK:                true,
				ConfirmedSpeech:   person.ConfirmedSpeech,
				PendingSpeech:     person.PendingSpeech,
			})
		}
	}
	if len(previews) == 0 {
		return nil
	}

	holders, err := s.holdersForPairs(ctx, seeds)
	if err != nil {
		return err
	}
	for i := range previews {
		if holder := holders[pairKey(previews[i].EpisodeID, previews[i].PersonID)]; holder != nil {
			previews[i].Holder = holder
		}
	}
	if q.ExpertID != 0 {
		if err := checkExclusions(s.db.WithContext(ctx), q.ExpertID, previews); err != nil {
			return err
		}
	}

	participants := make(map[uint][]SeedPreview, len(rows))
	for _, preview := range previews {
		if preview.OK || preview.Reason == "rejected" {
			participants[preview.EpisodeID] = append(participants[preview.EpisodeID], preview)
		}
	}
	for i := range rows {
		for _, person := range participants[rows[i].ID] {
			if rows[i].MatchID == 0 || rows[i].MatchID == person.PersonID {
				rows[i].People = append(rows[i].People, person)
			}
		}
	}
	return nil
}

// 同一标签在两处出现也只列一次，保留命中来源供筛选结果说明。
func (s *Service) discoveryTags(ctx Ctx, rows []DiscoveryEpisode) error {
	if len(rows) == 0 {
		return nil
	}
	seen := make(map[uint]bool, len(rows))
	ids := make([]uint, 0, len(rows))
	for _, row := range rows {
		if !seen[row.ID] {
			seen[row.ID] = true
			ids = append(ids, row.ID)
		}
	}
	var hits []struct {
		EpisodeID, TagID uint
		Name, Origin     string
	}
	err := s.db.WithContext(ctx).Raw(`SELECT e.id episode_id,t.id tag_id,t.name,'播客' origin FROM episodes e
 JOIN podcasts_tags pt ON pt.podcast_id=e.podcast_id JOIN tags t ON t.id=pt.tag_id WHERE e.id IN ?
 UNION SELECT et.episode_id,t.id,t.name,'单集' FROM episodes_tags et JOIN tags t ON t.id=et.tag_id WHERE et.episode_id IN ?
 ORDER BY 1,2,4`, ids, ids).Scan(&hits).Error
	if err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		row.TagSources = map[uint]string{}
		for _, hit := range hits {
			if row.ID != hit.EpisodeID {
				continue
			}
			if row.TagSources[hit.TagID] != "" {
				row.TagSources[hit.TagID] = "播客和单集"
				continue
			}
			row.TagSources[hit.TagID] = hit.Origin
			row.Tags = append(row.Tags, hit.Name)
		}
	}
	return nil
}
