package experts

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	pi "magicpodcast/internal/personidentity"
)

type DiscoveryQuery struct {
	ListTags    bool     `json:"list_tags,omitempty"`
	Tags        []uint   `json:"tags,omitempty"`
	GroupPeople bool     `json:"group_people,omitempty"`
	PersonID    uint     `json:"person_id,omitempty"`
	ExpertID    uint     `json:"expert_id"`
	Aliases     []string `json:"aliases,omitempty"`
	Mode        string   `json:"mode"`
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
	Tags        []string        `gorm:"-" json:"tags,omitempty"`
	TagSources  map[uint]string `gorm:"-" json:"tag_sources,omitempty"`
	MatchID     uint            `json:"match_id,omitempty"`
	Appearances int             `json:"appearances,omitempty"`
	ID          uint            `json:"id"`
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
}

const hasPerson = `EXISTS (SELECT 1 FROM episode_appearances a JOIN people n ON n.id=a.person_id WHERE ` + confirmedAppearance
const confirmedAppearance = `a.episode_id=e.id AND a.status='confirmed' AND a.source_version='artifact-'||v.id
AND EXISTS (SELECT 1 FROM person_user_confirmations c WHERE c.episode_id=e.id AND c.kind='person_name' AND c.person_id=n.id)
AND NOT EXISTS (SELECT 1 FROM person_appearance_overrides o
WHERE o.episode_id=e.id AND o.person_id=n.id AND o.excluded=1)`

const currentFragment = `FROM content_search_fragments f WHERE f.episode_id=e.id AND f.current=1 AND f.source_kind='transcript'
 AND f.source_version='artifact-'||v.id AND length(trim(f.text))>0 AND instr(lower(f.text),lower(?))>0`

func discoveryScope(db *gorm.DB, q DiscoveryQuery) (*gorm.DB, error) {
	base := db.Table("episodes e").Joins("JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL").
		Joins("LEFT JOIN episode_artifact_sets v ON v.episode_id=e.id AND v.is_current=1 AND length(v.transcript_sha256)=64").
		Where("e.deleted_at IS NULL")
	if q.From != "" && q.Until != "" && q.From > q.Until {
		return nil, ErrInvalidExpertRequest
	}
	if q.Offset < 0 || len(q.Aliases) > 100 || len(q.Episodes) > 500 || len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) > 100 || len([]rune(q.Query)) > 200 {
		return nil, ErrInvalidExpertRequest
	}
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
	for _, date := range []string{q.From, q.Until} {
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return nil, ErrInvalidExpertRequest
			}
		}
	}
	if q.From != "" {
		base = base.Where("date(e.published_date)>=?", q.From)
	}
	if q.Until != "" {
		base = base.Where("date(e.published_date)<=?", q.Until)
	}
	switch q.Transcript {
	case "yes":
		base = base.Where("v.id IS NOT NULL")
	case "no":
		base = base.Where("v.id IS NULL")
	case "":
	default:
		return nil, ErrInvalidExpertRequest
	}
	switch q.Confirmed {
	case "yes":
		base = base.Where(hasPerson + ")")
	case "no":
		base = base.Where("NOT " + hasPerson + ")")
	case "":
	default:
		return nil, ErrInvalidExpertRequest
	}
	term := strings.TrimSpace(q.Query)
	if (q.GroupPeople || q.PersonID != 0) && (q.Mode != "person" || len(q.Episodes) > 0 || q.GroupPeople && q.PersonID != 0) {
		return nil, ErrInvalidExpertRequest
	}
	switch q.Mode {
	case "person":
		if q.GroupPeople || q.PersonID != 0 {
			base = base.Joins("JOIN episode_appearances a ON a.episode_id=e.id JOIN people n ON n.id=a.person_id").Where(confirmedAppearance)
			if q.PersonID != 0 {
				base = base.Where("n.id=?", q.PersonID)
			}
		} else if len(q.Episodes) > 0 || term == "" && (q.Confirmed == "no" || q.Transcript == "no" || len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) > 0) {
			break
		}
		var matches []string
		var args []any
		for _, name := range append([]string{term}, q.Aliases...) {
			if len([]rune(name)) > 200 {
				return nil, ErrInvalidExpertRequest
			}
			name = strings.TrimSpace(name)
			if name == "" && term != "" {
				continue
			}
			matches = append(matches, `(instr(lower(n.display_name),lower(?))>0 OR EXISTS
 (SELECT 1 FROM person_aliases l WHERE l.person_id=n.id AND instr(lower(l.alias),lower(?))>0))`)
			args = append(args, name, name)
			if term == "" {
				break
			}
		}
		match := "(" + strings.Join(matches, " OR ") + ")"
		if q.GroupPeople || q.PersonID != 0 {
			base = base.Where(match, args...)
		} else {
			base = base.Where(hasPerson+" AND "+match+")", args...)
		}
	case "episode":
		if term != "" {
			base = base.Where("instr(lower(e.title),lower(?))>0 OR instr(lower(p.title),lower(?))>0", term, term)
		}
	case "content":
		if term == "" && len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) == 0 {
			return nil, fmt.Errorf("%w: 请输入内容关键词", ErrInvalidExpertRequest)
		}
		base = base.Where("(length(trim(e.show_notes))>0 AND instr(lower(e.show_notes),lower(?))>0) OR EXISTS (SELECT 1 "+currentFragment+")", term, term)
	default:
		return nil, ErrInvalidExpertRequest
	}
	return base, nil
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

func (s *Service) Discover(ctx Ctx, q DiscoveryQuery) (DiscoveryResults, error) {
	result := DiscoveryResults{Items: []DiscoveryEpisode{}}
	base, err := discoveryScope(s.db.WithContext(ctx), q)
	if err != nil {
		return result, err
	}
	selection := "e.id,e.title,p.title as podcast,coalesce(nullif(date(e.published_date),'0001-01-01'),'') as date,v.id IS NOT NULL as transcript"
	var args []any
	term := strings.TrimSpace(q.Query)
	if q.Mode == "content" {
		selection += `, coalesce((SELECT substr(f.text,max(1,instr(lower(f.text),lower(?))-35),100) ` + currentFragment + ` ORDER BY f.fragment_order LIMIT 1),'') as hit,
 coalesce((SELECT f.start_ms ` + currentFragment + ` ORDER BY f.fragment_order LIMIT 1),-1) as position,
 coalesce((SELECT f.fragment_order ` + currentFragment + ` ORDER BY f.fragment_order LIMIT 1),-1) as fragment, 'artifact-'||v.id as source,
 CASE WHEN instr(lower(e.show_notes),lower(?))>0 THEN substr(e.show_notes,max(1,instr(lower(e.show_notes),lower(?))-35),100) ELSE '' END as notes`
		args = []any{term, term, term, term, term, term}
	}
	selection += ",coalesce(nullif(e.image_url,''),nullif(p.custom_cover_url,''),p.cover_url,'') AS cover"
	// 以当前有效人物编号分组，先确定全范围集数与最近一集，再按身份翻页。
	order := "e.published_date DESC,e.id DESC"
	if q.GroupPeople {
		ranked := base.Select(selection + `,n.id as match_id,
   count(*) over(partition by n.id) as appearances,
   row_number() over(partition by n.id order by ` + order + `) as seq, e.published_date as published`)
		base = s.db.WithContext(ctx).Table("(?) ranked", ranked).Where("seq=1")
		selection = "*"
		order = "published DESC,id DESC,match_id"
	}
	if err := base.Session(&gorm.Session{}).Count(&result.Total).Error; err != nil {
		return result, err
	}
	var rows []DiscoveryEpisode
	if err := base.Select(selection, args...).Order(order).Limit(12).Offset(q.Offset).Scan(&rows).Error; err != nil {
		return result, err
	}
	if q.Mode == "episode" || len(q.Tags)+len(q.PodcastTags)+len(q.EpisodeTags) > 0 {
		if err := s.discoveryTags(ctx, rows); err != nil {
			return result, err
		}
	}
	var seeds []AppearanceSeed
	for i := range rows {
		row := &rows[i]
		if !row.Transcript {
			continue
		}
		view, err := s.people.ListEpisodePeople(ctx, row.ID)
		if err != nil {
			return result, err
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
			if person.Status != pi.StatusConfirmed || row.MatchID != 0 && row.MatchID != person.ID || q.PersonID != 0 && person.ID != q.PersonID {
				continue
			}
			if q.Mode == "person" && term != "" && len(q.Episodes) == 0 && row.MatchID == 0 && q.PersonID == 0 && !personTermMatches(person, append([]string{term}, q.Aliases...)) {
				continue
			}
			seeds = append(seeds, AppearanceSeed{EpisodeID: row.ID, PersonID: person.ID})
		}
	}
	previews, err := s.previewSelections(ctx, seeds, q.ExpertID, false)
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
		// 标签选择独立于当前筛选条件，清空查询后仍可找到两种来源。
		ids := []uint{}
		err := s.db.WithContext(ctx).Raw(`SELECT DISTINCT tag_id FROM podcasts_tags pt JOIN podcasts p ON p.id=pt.podcast_id AND p.deleted_at IS NULL
 WHERE EXISTS (SELECT 1 FROM episodes e WHERE e.podcast_id=p.id AND e.deleted_at IS NULL)
 UNION SELECT t.tag_id FROM episodes_tags t JOIN episodes e ON e.id=t.episode_id AND e.deleted_at IS NULL
 JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL`).Scan(&ids).Error
		if err != nil {
			return result, err
		}
		result.AvailableTags = &ids
	}
	return result, nil
}

// 同一标签在两处出现也只列一次，保留命中来源供筛选结果说明。
func (s *Service) discoveryTags(ctx Ctx, rows []DiscoveryEpisode) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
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
