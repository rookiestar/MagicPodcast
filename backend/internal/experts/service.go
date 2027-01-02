package experts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

// maxSampleCount 详情与预览携带的发言样本条数上限。
const maxSampleCount = 3

// maxListLimit 列表单页上限。
const maxListLimit = 200

// Ctx 上下文别名。
type Ctx = context.Context

// Module 是专家库对 handler 与后续工单暴露的合同。
type Module interface {
	CheckSeed(ctx Ctx, req IdentityRequest) (IdentityResult, error)
	Discover(ctx Ctx, query DiscoveryQuery) (DiscoveryResults, error)
	PreviewSeeds(ctx Ctx, seeds []AppearanceSeed) ([]SeedPreview, error)
	Create(ctx Ctx, request CreateRequest) (ExpertDetail, error)
	List(ctx Ctx, query ListQuery) (ExpertList, error)
	Get(ctx Ctx, expertID uint) (ExpertDetail, error)
	Update(ctx Ctx, expertID uint, request UpdateRequest) (ExpertDetail, error)
	SetStatus(ctx Ctx, expertID uint, status string) (ExpertDetail, error)
	AddAppearances(ctx Ctx, expertID uint, seeds []AppearanceSeed) (ExpertDetail, error)
	RemoveAppearance(ctx Ctx, expertID uint, appearanceID uint, reason string) (ExpertDetail, error)
	PreviewMerge(ctx Ctx, targetID, sourceID uint) (MergePreview, error)
	Merge(ctx Ctx, targetID, sourceID uint) (ExpertDetail, error)
	PreviewSplit(ctx Ctx, expertID uint, request SplitRequest) (SplitPreview, error)
	Split(ctx Ctx, expertID uint, request SplitRequest) (ExpertDetail, error)
	Operations(ctx Ctx, expertID uint) ([]OperationView, error)
	PreviewUndo(ctx Ctx, expertID uint) (UndoPreview, error)
	Undo(ctx Ctx, expertID, operationID uint) (*ExpertDetail, error)
	Delete(ctx Ctx, expertID uint) error
	// ExpertForPerson 按（单集, 人物）精确配对查询持有档案；episodeID=0 时退化为
	// 仅按人物查询（兼容旧调用方，面板必须传单集以避免跨集误判）。
	ExpertForPerson(ctx Ctx, personID uint, episodeID uint) (*ExpertRef, error)
	// Timeline 观点与履历时间线（失效引文即时退出）。
	Timeline(ctx Ctx, expertID uint) (TimelineDetail, error)
	// ExtractStatements 整理一次出场的观点（幂等；失败可重试；额度暂停可恢复）。
	ExtractStatements(ctx Ctx, expertID, episodeID uint) (ExpertDetail, error)
	// RebuildStatements 从有效来源重建（只重算受影响；用户撤销不复活）。
	RebuildStatements(ctx Ctx, expertID uint) (TimelineDetail, error)
	// WithdrawStatement / RestoreStatement 用户对单条观点的撤销与恢复。
	WithdrawStatement(ctx Ctx, expertID, statementID uint, reason string) (TimelineDetail, error)
	RestoreStatement(ctx Ctx, expertID, statementID uint) (TimelineDetail, error)
}

// PeopleSource 专家库依赖的人物事实来源。personidentity.Module 天然满足该接口；
// 仅依赖这两个方法保持耦合最小：单集人物视图与可靠发言。
type PeopleSource interface {
	ListEpisodePeople(ctx Ctx, episodeID uint) (personidentity.EpisodePeople, error)
	ReliableSpeech(ctx Ctx, episodeID, personID uint) ([]personidentity.AttributionFact, error)
}

// Service 专家库服务。
type Service struct {
	chat      ChatGenerator
	public    *PublicWorker
	db        *gorm.DB
	people    PeopleSource
	now       func() time.Time
	extractor StatementExtractor
}

// WithStatementExtractor 注入观点整理实现（trial+codexruntime 真实实现；测试用替身）。
// 未注入时整理接口返回 ErrExtractionUnavailable，其余功能不受影响。
func (s *Service) WithStatementExtractor(extractor StatementExtractor) *Service {
	s.extractor = extractor
	return s
}

// NewService 构建服务。people 为人物模块，出场校验与发言样本均经它核对。
func NewService(db *gorm.DB, people PeopleSource) (*Service, error) {
	if db == nil {
		return nil, errors.New("experts: db is nil")
	}
	if people == nil {
		return nil, errors.New("experts: people module is nil")
	}
	return &Service{db: db, people: people, now: time.Now}, nil
}

// WithNow 覆盖时钟（测试用）。
func (s *Service) WithNow(now func() time.Time) *Service {
	s.now = now
	return s
}

// SeedInvalidError 部分出场无法直接建档，携带逐行预览供前端引导核对。
type SeedInvalidError struct {
	Previews []SeedPreview
}

func (e *SeedInvalidError) Error() string {
	return "部分出场尚无有效归属，请先在人物与发言中核对"
}

// episodeInfo 单集展示信息。
type episodeInfo struct {
	ID           uint
	Title        string
	PodcastID    uint
	PodcastTitle string
	PublishedAt  time.Time
	Deleted      bool
}

// loadEpisodeInfos 批量读取单集信息（含软删，用于区分「单集已删除」）。
func (s *Service) loadEpisodeInfos(ids []uint) (map[uint]episodeInfo, error) {
	result := make(map[uint]episodeInfo, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var rows []struct {
		ID           uint
		Title        string
		PodcastID    uint
		PodcastTitle string
		PublishedAt  time.Time
		DeletedAt    gorm.DeletedAt
	}
	err := s.db.Table("episodes").
		Select("episodes.id, episodes.title, episodes.podcast_id, episodes.published_date AS published_at, podcasts.title AS podcast_title, episodes.deleted_at").
		Joins("LEFT JOIN podcasts ON podcasts.id = episodes.podcast_id").
		Where("episodes.id IN ?", ids).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("experts: load episodes: %w", err)
	}
	for _, row := range rows {
		result[row.ID] = episodeInfo{
			ID:           row.ID,
			Title:        row.Title,
			PodcastID:    row.PodcastID,
			PodcastTitle: row.PodcastTitle,
			PublishedAt:  row.PublishedAt,
			Deleted:      row.DeletedAt.Valid,
		}
	}
	return result, nil
}

// peopleView 单集人物视图的缓存。
type peopleView struct {
	people    map[uint]personidentity.PersonView
	excluded  map[uint]bool
	version   string
	available bool
	reason    string
}

func (s *Service) loadPeopleView(ctx Ctx, episodeID uint) peopleView {
	view := peopleView{people: map[uint]personidentity.PersonView{}, excluded: map[uint]bool{}}
	epPeople, err := s.people.ListEpisodePeople(ctx, episodeID)
	if err != nil {
		view.available = false
		view.reason = "person_facts_unavailable"
		return view
	}
	view.available = true
	view.version = epPeople.SourceVersion
	for _, person := range epPeople.People {
		view.people[person.ID] = person
	}
	for _, excluded := range epPeople.ExcludedPeople {
		view.excluded[excluded.ID] = true
	}
	return view
}

// speechSamples 读取可靠发言并转成样本。
func (s *Service) speechSamples(ctx Ctx, episodeID, personID uint) ([]SpeechSample, error) {
	facts, err := s.people.ReliableSpeech(ctx, episodeID, personID)
	if err != nil {
		return nil, err
	}
	samples := make([]SpeechSample, 0, len(facts))
	for _, fact := range facts {
		if len(samples) >= maxSampleCount {
			break
		}
		warning := ""
		if hasTrackingConflict(fact.Text) {
			warning = "含有代班、引用或转述线索，不能据此归纳本人立场。"
		}
		samples = append(samples, SpeechSample{
			Speaker: fact.SpeakerLabel, Caution: warning,
			FragmentOrder: fact.FragmentOrder,
			StartMS:       fact.StartMS,
			Text:          fact.Text,
			SourceVersion: fact.SourceVersion,
		})
	}
	return samples, nil
}

// holderForPair 查询（单集,人物）配对当前的生效档案。
func (s *Service) holderForPair(ctx Ctx, episodeID, personID uint) (*ExpertRef, error) {
	var row models.ExpertAppearance
	err := s.db.Where("episode_id = ? AND person_id = ? AND status = ?", episodeID, personID, models.ExpertAppearanceActive).
		Order("updated_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("experts: load holder: %w", err)
	}
	return s.expertRef(ctx, row.ExpertID)
}

func (s *Service) expertRef(ctx Ctx, expertID uint) (*ExpertRef, error) {
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("experts: load expert: %w", err)
	}
	return &ExpertRef{ID: expert.ID, DisplayName: expert.DisplayName, Affiliation: expert.Affiliation}, nil
}

// holdersForPairs 批量查询配对持有档案。
func (s *Service) holdersForPairs(ctx Ctx, seeds []AppearanceSeed) (map[string]*ExpertRef, error) {
	holders := map[string]*ExpertRef{}
	if len(seeds) == 0 {
		return holders, nil
	}
	type pairRow struct {
		EpisodeID   uint
		PersonID    uint
		ExpertID    uint
		ExpertName  string
		Affiliation string
	}
	var rows []pairRow
	err := s.db.Table("expert_appearances").
		Select("expert_appearances.episode_id, expert_appearances.person_id, expert_appearances.expert_id, experts.display_name AS expert_name, experts.affiliation").
		Joins("JOIN experts ON experts.id = expert_appearances.expert_id AND experts.deleted_at IS NULL").
		Where("expert_appearances.status = ? AND expert_appearances.deleted_at IS NULL", models.ExpertAppearanceActive).
		Where("(expert_appearances.episode_id, expert_appearances.person_id) IN ?", pairTuples(seeds)).
		Order("expert_appearances.updated_at DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("experts: load holders: %w", err)
	}
	for _, row := range rows {
		key := pairKey(row.EpisodeID, row.PersonID)
		if _, exists := holders[key]; !exists {
			holders[key] = &ExpertRef{ID: row.ExpertID, DisplayName: row.ExpertName, Affiliation: row.Affiliation}
		}
	}
	return holders, nil
}

func pairKey(episodeID, personID uint) string {
	return fmt.Sprintf("%d:%d", episodeID, personID)
}

func pairTuples(seeds []AppearanceSeed) [][]uint {
	tuples := make([][]uint, 0, len(seeds))
	for _, seed := range seeds {
		tuples = append(tuples, []uint{seed.EpisodeID, seed.PersonID})
	}
	return tuples
}

// PreviewSeeds 逐行预览所选出场：单集信息、人物状态、发言样本与已有档案。
func (s *Service) PreviewSeeds(ctx Ctx, seeds []AppearanceSeed) ([]SeedPreview, error) {
	if len(seeds) == 0 {
		return []SeedPreview{}, nil
	}
	return s.previewSelections(ctx, seeds, seeds[0].PreviewTarget, true)
}

func (s *Service) previewSelections(ctx Ctx, seeds []AppearanceSeed, target uint, bind bool) ([]SeedPreview, error) {
	return s.previewSelectionsWithViews(ctx, seeds, target, bind, nil)
}

func peopleViewFromEpisodePeople(epPeople personidentity.EpisodePeople) peopleView {
	view := peopleView{
		people:    make(map[uint]personidentity.PersonView, len(epPeople.People)),
		excluded:  make(map[uint]bool, len(epPeople.ExcludedPeople)),
		version:   epPeople.SourceVersion,
		available: true,
	}
	for _, person := range epPeople.People {
		view.people[person.ID] = person
	}
	for _, excluded := range epPeople.ExcludedPeople {
		view.excluded[excluded.ID] = true
	}
	return view
}

func (s *Service) previewSelectionsWithViews(ctx Ctx, seeds []AppearanceSeed, target uint, bind bool, preloaded map[uint]personidentity.EpisodePeople) ([]SeedPreview, error) {
	clean := normalizeSeeds(seeds)
	if len(clean) == 0 {
		return []SeedPreview{}, nil
	}
	episodeIDs := make([]uint, 0, len(clean))
	seenEp := make(map[uint]bool, len(clean))
	for _, seed := range clean {
		if !seenEp[seed.EpisodeID] {
			seenEp[seed.EpisodeID] = true
			episodeIDs = append(episodeIDs, seed.EpisodeID)
		}
	}
	infos, err := s.loadEpisodeInfos(episodeIDs)
	if err != nil {
		return nil, err
	}
	holders, err := s.holdersForPairs(ctx, clean)
	if err != nil {
		return nil, err
	}
	hasArtifacts := s.db.Migrator().HasTable("episode_artifact_sets")
	var trackingMap map[uint]trackingEpisode
	if hasArtifacts {
		trackingMap, err = trackingEpisodesByIDs(s.db.WithContext(ctx), episodeIDs)
		if err != nil {
			return nil, err
		}
	}
	peopleCache := make(map[uint]peopleView, len(episodeIDs))
	for epID, epPeople := range preloaded {
		peopleCache[epID] = peopleViewFromEpisodePeople(epPeople)
	}
	previews := make([]SeedPreview, 0, len(clean))
	for _, seed := range clean {
		preview := SeedPreview{EpisodeID: seed.EpisodeID, PersonID: seed.PersonID}
		info, exists := infos[seed.EpisodeID]
		if !exists || info.Deleted || info.Title == "" {
			preview.Reason = "episode_missing"
			previews = append(previews, preview)
			continue
		}
		preview.EpisodeTitle = info.Title
		preview.PodcastTitle = info.PodcastTitle
		if !info.PublishedAt.IsZero() {
			preview.PublishedAt = info.PublishedAt.Format("2006-01-02")
		}
		pview, cached := peopleCache[seed.EpisodeID]
		if !cached {
			pview = s.loadPeopleView(ctx, seed.EpisodeID)
			peopleCache[seed.EpisodeID] = pview
		}
		if !pview.available {
			preview.Reason = pview.reason
			previews = append(previews, preview)
			continue
		}
		person, known := pview.people[seed.PersonID]
		if !known {
			preview.Reason = "not_participant"
			previews = append(previews, preview)
			continue
		}
		preview.PersonName = person.DisplayName
		preview.Aliases = person.Aliases
		preview.Role = person.Role
		preview.IdentityNote = person.IdentityNote
		preview.IdentityConfirmed = person.EvidenceKind == "user_confirmation"
		preview.ConfirmedSpeech = person.ConfirmedSpeech
		preview.PendingSpeech = person.PendingSpeech
		if pview.excluded[seed.PersonID] {
			preview.Reason = "excluded"
			previews = append(previews, preview)
			continue
		}
		if person.Status != personidentity.StatusConfirmed {
			preview.Reason = "person_pending"
			previews = append(previews, preview)
			continue
		}
		preview.OK = true

		if samples, err := s.speechSamples(ctx, seed.EpisodeID, seed.PersonID); err == nil {
			preview.Samples = samples
		}
		preview.source = pview.version
		preview.SourceVersion = pview.version
		if strings.HasPrefix(pview.version, "artifact-") && hasArtifacts {
			ep, found := trackingMap[seed.EpisodeID]
			if !found || ep.version() != pview.version {
				return nil, ErrSourcesChanged
			}
			preview.snapshot = trackingDigest(ep)
		}
		preview.Revision = trackingDigest([]any{seed.EpisodeID, seed.PersonID, pview.version, person, preview.Samples, preview.snapshot})
		if holder := holders[pairKey(seed.EpisodeID, seed.PersonID)]; holder != nil {
			preview.Holder = holder
		}
		previews = append(previews, preview)
	}
	if bind && target == 0 {
		for _, row := range previews {
			if row.Holder != nil {
				target = row.Holder.ID
				break
			}
		}
	}
	if target != 0 {
		if err := checkExclusions(s.db.WithContext(ctx), target, previews); err != nil {
			return nil, err
		}
	}
	if bind {
		if err := bindReview(s.db.WithContext(ctx), target, previews); err != nil {
			return nil, err
		}
	}
	return previews, nil
}

func normalizeSeeds(seeds []AppearanceSeed) []AppearanceSeed {
	seen := map[string]bool{}
	clean := make([]AppearanceSeed, 0, len(seeds))
	for _, seed := range seeds {
		if seed.EpisodeID == 0 || seed.PersonID == 0 {
			continue
		}
		key := pairKey(seed.EpisodeID, seed.PersonID)
		if seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, seed)
	}
	return clean
}

// validateSeeds 所有出场均可建档时返回预览行；任一不可用即返回引导错误。
func (s *Service) validateSeeds(ctx Ctx, seeds []AppearanceSeed, target uint) ([]SeedPreview, error) {
	previews, err := s.previewSelections(ctx, seeds, target, true)
	if err != nil {
		return nil, err
	}
	for i, preview := range previews {
		if preview.Reason == "rejected" {
			return nil, fmt.Errorf("%w: 已人工排除，请在原档案的追踪记录中恢复待核对", ErrExpertConflict)
		}
		if !preview.OK {
			return nil, &SeedInvalidError{Previews: previews}
		}
		if seeds[i].Reviewed != "" && seeds[i].Reviewed != preview.Revision {
			return nil, ErrSourcesChanged
		}
	}
	return previews, nil
}

func sanitizeAliases(aliases []string) []string {
	clean := make([]string, 0, len(aliases))
	seen := map[string]bool{}
	for _, alias := range aliases {
		alias = strings.TrimSpace(alias)
		if alias == "" || len([]rune(alias)) > 200 {
			continue
		}
		if seen[alias] {
			continue
		}
		seen[alias] = true
		clean = append(clean, alias)
	}
	return clean
}

// 手动确认只适用于用户看到的这一次出场，不能跨人物或版本复用。
func checkIdentities(seeds []AppearanceSeed, previews []SeedPreview) error {
	reference := seeds[0].PersonID
	seen := map[uint]uint{}
	for i, seed := range seeds {
		if id := seen[seed.EpisodeID]; id != 0 && id != seed.PersonID {
			return fmt.Errorf("%w: 同一集有多位发言人，请回到单集核对", ErrExpertConflict)
		}
		seen[seed.EpisodeID] = seed.PersonID
		if seed.PersonID != reference && (seed.Reviewed == "" || seed.Reviewed != previews[i].Revision) {
			return fmt.Errorf("%w: 请逐集确认「%s」与目标人物是同一人", ErrInvalidExpertRequest, previews[i].PersonName)
		}
	}
	return nil
}

// Create 建档。重复提交同一组出场且均属同一档案时幂等返回该档案，不重复建档。
func (s *Service) Create(ctx Ctx, request CreateRequest) (ExpertDetail, error) {
	seeds, waiting, err := splitForReview(request.Appearances, true)
	if err != nil {
		return ExpertDetail{}, err
	}
	if len(seeds) == 0 {
		return ExpertDetail{}, fmt.Errorf("%w: 未选定任何出场，不会自动建档", ErrInvalidExpertRequest)
	}
	if len([]rune(strings.TrimSpace(request.DisplayName))) > 200 {
		return ExpertDetail{}, fmt.Errorf("%w: 展示名过长", ErrInvalidExpertRequest)
	}
	holders, err := s.holdersForPairs(ctx, seeds)
	if err != nil {
		return ExpertDetail{}, err
	}
	heldBy := map[uint]*ExpertRef{}
	heldCount := 0
	for _, seed := range seeds {
		if holder := holders[pairKey(seed.EpisodeID, seed.PersonID)]; holder != nil {
			heldCount++
			heldBy[holder.ID] = holder
		}
	}
	// 幂等：所有选中的配对都已属于同一档案 → 返回该档案。
	if len(heldBy) == 1 && heldCount == len(seeds) {
		for _, holder := range heldBy {
			if err := s.verifyPendingRetry(ctx, holder.ID, waiting); err != nil {
				return ExpertDetail{}, err
			}
			return s.Get(ctx, holder.ID)
		}
	}
	previews, err := s.validateSeeds(ctx, seeds, 0)
	if err != nil {
		return ExpertDetail{}, err
	}
	if len(heldBy) > 0 {
		for _, preview := range previews {
			if preview.Holder != nil {
				return ExpertDetail{}, fmt.Errorf("%w: 出场「%s · %s」已被档案「%s」关联，可前往该档案追加出场或合并", ErrExpertConflict, preview.PodcastTitle, preview.EpisodeTitle, preview.Holder.DisplayName)
			}
		}
		return ExpertDetail{}, fmt.Errorf("%w: 所选出场分属多个已有档案，请先合并", ErrExpertConflict)
	}

	if err := checkIdentities(seeds, previews); err != nil {
		return ExpertDetail{}, err
	}
	displayName := strings.TrimSpace(request.DisplayName)
	if displayName == "" {
		displayName = previews[0].PersonName
	}
	if displayName == "" {
		return ExpertDetail{}, fmt.Errorf("%w: 缺少展示名", ErrInvalidExpertRequest)
	}

	// 版本读取走人物模块（内部自带事务），必须在开外层事务之前完成：
	// SQLite 连接池会被钳制为 1，事务内再取连接会自我死锁。
	held, err := s.prepareReview(ctx, waiting, 0, seeds)
	if err != nil {
		return ExpertDetail{}, err
	}
	sourceVersions := make(map[uint]string, len(previews))
	for _, preview := range previews {
		sourceVersions[preview.EpisodeID] = preview.source
	}
	var created models.Expert
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := recheckSelected(tx, previews, 0); err != nil {
			return err
		}
		created = models.Expert{
			DisplayName:        displayName,
			Affiliation:        strings.TrimSpace(request.Affiliation),
			DisambiguationNote: strings.TrimSpace(request.DisambiguationNote),
			Status:             models.ExpertStatusActive,
		}
		if err := tx.Create(&created).Error; err != nil {
			return fmt.Errorf("experts: create expert: %w", err)
		}
		if err := replaceAliases(tx, created.ID, sanitizeAliases(request.Aliases)); err != nil {
			return err
		}
		addedVia := request.AddedVia
		if addedVia == "" {
			addedVia = "single_episode"
		}
		for _, preview := range previews {
			if err := tx.Create(&models.ExpertAppearance{
				ExpertID:      created.ID,
				EpisodeID:     preview.EpisodeID,
				PersonID:      preview.PersonID,
				SourceVersion: sourceVersions[preview.EpisodeID],
				Basis:         models.ExpertBasisUserConfirmed,
				Status:        models.ExpertAppearanceActive,
				AddedVia:      addedVia,
			}).Error; err != nil {
				return fmt.Errorf("experts: create appearance: %w", err)
			}
		}
		if err := s.queueReview(ctx, tx, created.ID, held); err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{
			"expert_id": created.ID,
			"seeds":     seeds,
		})
		return recordOperation(tx, created.ID, models.ExpertOperationCreate,
			fmt.Sprintf("建立档案「%s」，关联 %d 个出场", displayName, len(previews)), string(payload))
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	return s.Get(ctx, created.ID)
}

// currentSourceVersion 读取人物模块当前可靠版本；不可用时留空（有效性判定按人物事实兜底）。
func (s *Service) currentSourceVersion(ctx Ctx, episodeID uint) string {
	view := s.loadPeopleView(ctx, episodeID)
	if view.available {
		return view.version
	}
	return ""
}

func replaceAliases(tx *gorm.DB, expertID uint, aliases []string) error {
	var current []models.ExpertAlias
	if err := tx.Where("expert_id = ?", expertID).Find(&current).Error; err != nil {
		return fmt.Errorf("experts: load aliases: %w", err)
	}
	desired := map[string]bool{}
	for _, alias := range aliases {
		desired[alias] = true
	}
	kept := map[string]bool{}
	for _, row := range current {
		if desired[row.Alias] {
			kept[row.Alias] = true
			continue
		}
		if err := tx.Delete(&row).Error; err != nil {
			return fmt.Errorf("experts: delete alias: %w", err)
		}
	}
	for _, alias := range aliases {
		if kept[alias] {
			continue
		}
		if err := tx.Create(&models.ExpertAlias{ExpertID: expertID, Alias: alias, CreatedAt: time.Now()}).Error; err != nil {
			return fmt.Errorf("experts: create alias: %w", err)
		}
	}
	return nil
}

// List 按姓名、别名、机构与消歧说明查找专家。
func (s *Service) List(ctx Ctx, query ListQuery) (ExpertList, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	offset := query.Offset
	if offset < 0 {
		offset = 0
	}
	base := s.db.Model(&models.Expert{})
	switch query.Status {
	case models.ExpertStatusActive, models.ExpertStatusPaused:
		base = base.Where("status = ?", query.Status)
	case "", "all":
	default:
		return ExpertList{}, fmt.Errorf("%w: 未知状态筛选", ErrInvalidExpertRequest)
	}
	// 搜索、议题过滤与当前页展示共用同一次证据核对，仅保留议题名。
	byExpert := make(map[uint][]string)
	latest := make(map[uint]StatementView)
	topicsFor := func(id uint) ([]string, error) {
		if topics, found := byExpert[id]; found {
			return topics, nil
		}
		timeline, err := s.Timeline(ctx, id)
		if err != nil {
			return nil, err
		}
		var topics []string
		for _, item := range timeline.Topics {
			topics = append(topics, item.Topic)
			for _, view := range item.Statements {
				if !view.Valid || view.Status != models.ExpertStatementActive || view.Kind != models.ExpertStatementViewpoint {
					continue
				}
				old, found := latest[id]
				if !found || view.PublishedAt.After(old.PublishedAt) || view.PublishedAt.Equal(old.PublishedAt) && view.ID > old.ID {
					latest[id] = view
				}
			}
		}
		byExpert[id] = topics
		return topics, nil
	}
	q := strings.TrimSpace(query.Query)
	if q != "" {
		pattern := "%" + q + "%"
		var candidates, matches []uint
		if err := s.db.Model(&models.ExpertStatement{}).Where("topic LIKE ? AND status = ?", pattern, models.ExpertStatementActive).Distinct("expert_id").Pluck("expert_id", &candidates).Error; err != nil {
			return ExpertList{}, err
		}
		var publicIDs []uint
		if err := s.db.Model(&models.ExpertPublicSource{}).Where("topic LIKE ? AND status = 'active'", pattern).Distinct("expert_id").Pluck("expert_id", &publicIDs).Error; err != nil {
			return ExpertList{}, err
		}
		for _, id := range publicIDs {
			sources, err := s.PublicEvidence(ctx, id)
			if errors.Is(err, ErrExpertNotFound) {
				continue
			}
			if err != nil {
				return ExpertList{}, err
			}
			for _, source := range sources {
				if strings.Contains(strings.ToLower(source.Topic), strings.ToLower(q)) {
					matches = append(matches, id)
					break
				}
			}
		}
		for _, id := range candidates {
			topics, err := topicsFor(id)
			if errors.Is(err, ErrExpertNotFound) {
				continue
			}
			if err != nil {
				return ExpertList{}, err
			}
			for _, topic := range topics {
				if strings.Contains(strings.ToLower(topic), strings.ToLower(q)) {
					matches = append(matches, id)
					break
				}
			}
		}
		base = base.Where(
			"display_name LIKE ? OR affiliation LIKE ? OR disambiguation_note LIKE ? OR id IN (SELECT expert_id FROM expert_aliases WHERE alias LIKE ?) OR id IN ?",
			pattern, pattern, pattern, pattern, matches,
		)
	}
	filterTopic := strings.TrimSpace(query.Topic)
	counts := map[string]int{}
	if !query.Picker && offset == 0 || filterTopic != "" {
		var ids, selected []uint
		if err := base.Session(&gorm.Session{}).Pluck("id", &ids).Error; err != nil {
			return ExpertList{}, err
		}
		for _, id := range ids {
			topics, err := topicsFor(id)
			if err != nil {
				return ExpertList{}, err
			}
			for _, topic := range topics {
				counts[topic]++
				if topic == filterTopic {
					selected = append(selected, id)
				}
			}
		}
		if filterTopic != "" {
			base = base.Where("id IN ?", selected)
		}
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return ExpertList{}, fmt.Errorf("experts: count list: %w", err)
	}
	var experts []models.Expert
	if query.Picker {
		var refs []models.Expert
		if err := base.Select("id, display_name, affiliation, status").Order("updated_at DESC, id DESC").Limit(limit).Offset(offset).Find(&refs).Error; err != nil {
			return ExpertList{}, err
		}
		items := make([]ExpertListItem, 0, len(refs))
		for _, e := range refs {
			items = append(items, ExpertListItem{ID: e.ID, DisplayName: e.DisplayName, Affiliation: e.Affiliation, Status: e.Status, Aliases: []string{}})
		}
		return ExpertList{Items: items, Total: total}, nil
	}
	if err := base.Order("updated_at DESC, id DESC").Limit(limit).Offset(offset).Find(&experts).Error; err != nil {
		return ExpertList{}, fmt.Errorf("experts: list: %w", err)
	}
	items := make([]ExpertListItem, 0, len(experts))
	if len(experts) > 0 {
		ids := make([]uint, 0, len(experts))
		for _, expert := range experts {
			ids = append(ids, expert.ID)
		}
		var aliasRows []models.ExpertAlias
		if err := s.db.Where("expert_id IN ?", ids).Order("id").Find(&aliasRows).Error; err != nil {
			return ExpertList{}, fmt.Errorf("experts: list aliases: %w", err)
		}
		aliasMap := map[uint][]string{}
		for _, row := range aliasRows {
			aliasMap[row.ExpertID] = append(aliasMap[row.ExpertID], row.Alias)
		}
		type progress struct {
			ExpertID  uint
			Completed int
			Last      string
		}
		var totals []progress
		if err := s.db.Table("expert_extractions x").
			Select("x.expert_id,count(distinct x.episode_id) as completed,max(date(x.finished_at)) as last").
			Joins("join expert_appearances a on a.expert_id=x.expert_id and a.person_id=x.person_id and a.episode_id=x.episode_id and a.deleted_at is null and a.status=?", models.ExpertAppearanceActive).
			Where("x.expert_id in ? and x.status=?", ids, models.ExpertExtractionCompleted).
			Group("x.expert_id").Scan(&totals).Error; err != nil {
			return ExpertList{}, err
		}
		byID := map[uint]progress{}
		for _, item := range totals {
			byID[item.ExpertID] = item
		}
		pendingByID, err := s.pendingTrackingCounts(ctx, ids)
		if err != nil {
			return ExpertList{}, err
		}
		for _, expert := range experts {
			if err := ctx.Err(); err != nil {
				return ExpertList{}, err
			}
			itemAliases := aliasMap[expert.ID]
			if itemAliases == nil {
				itemAliases = []string{}
			}
			detail, err := s.loadExpertDetail(ctx, expert.ID)
			if err != nil {
				return ExpertList{}, err
			}
			topics, err := topicsFor(expert.ID)
			if err != nil {
				return ExpertList{}, err
			}

			view := latest[expert.ID]
			summary := view.Statement
			if view.Conditions != "" {
				summary += "（" + view.Conditions + "）"
			}
			date := ""
			for _, a := range detail.Appearances {
				if a.Valid && a.PublishedAt > date {
					date = a.PublishedAt
				}
			}
			items = append(items, ExpertListItem{
				LatestView: summary, LatestDate: date, Topics: topics, ReviewCount: detail.Stats.NeedsReviewCount + pendingByID[expert.ID], ValidCount: detail.Stats.ValidCount,
				ID:                 expert.ID,
				DisplayName:        expert.DisplayName,
				Affiliation:        expert.Affiliation,
				DisambiguationNote: expert.DisambiguationNote,
				Aliases:            itemAliases,
				Status:             expert.Status,
				EpisodeCount:       detail.Stats.EpisodeCount,
				CompletedCount:     byID[expert.ID].Completed, LastExtraction: byID[expert.ID].Last,
				CreatedAt: expert.CreatedAt,
				UpdatedAt: expert.UpdatedAt,
			})
		}
	}
	return ExpertList{Items: items, Total: total, TopicCounts: counts}, nil
}

// Get 档案详情：出场逐行按当前事实判定有效性，样本仅取当前可靠发言。
func (s *Service) Get(ctx Ctx, expertID uint) (ExpertDetail, error) {
	detail, err := s.loadExpertDetail(ctx, expertID)
	if err != nil {
		return ExpertDetail{}, err
	}
	// 尚未正式关联的待办单独计数，不能计入出场、可用发言或观点。
	counts, err := s.pendingTrackingCounts(ctx, []uint{expertID})
	if err != nil {
		return ExpertDetail{}, err
	}
	detail.Stats.PendingCount = counts[expertID]
	return detail, nil
}

func (s *Service) loadExpertDetail(ctx Ctx, expertID uint) (ExpertDetail, error) {
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ExpertDetail{}, ErrExpertNotFound
		}
		return ExpertDetail{}, fmt.Errorf("experts: load expert: %w", err)
	}
	var aliasRows []models.ExpertAlias
	if err := s.db.Where("expert_id = ?", expertID).Order("id").Find(&aliasRows).Error; err != nil {
		return ExpertDetail{}, fmt.Errorf("experts: load aliases: %w", err)
	}
	aliases := make([]string, 0, len(aliasRows))
	for _, row := range aliasRows {
		aliases = append(aliases, row.Alias)
	}
	var appearanceRows []models.ExpertAppearance
	if err := s.db.Where("expert_id = ? AND status = ?", expertID, models.ExpertAppearanceActive).
		Order("id").Find(&appearanceRows).Error; err != nil {
		return ExpertDetail{}, fmt.Errorf("experts: load appearances: %w", err)
	}
	views, stats, err := s.appearanceViews(ctx, appearanceRows)
	if err != nil {
		return ExpertDetail{}, err
	}
	return ExpertDetail{
		ID:                 expert.ID,
		DisplayName:        expert.DisplayName,
		Affiliation:        expert.Affiliation,
		DisambiguationNote: expert.DisambiguationNote,
		Aliases:            aliases,
		Status:             expert.Status,
		Appearances:        views,
		Stats:              stats,
		CreatedAt:          expert.CreatedAt,
		UpdatedAt:          expert.UpdatedAt,
	}, nil
}

// appearanceViews 组装出场视图并统计。
func (s *Service) appearanceViews(ctx Ctx, rows []models.ExpertAppearance) ([]AppearanceView, ExpertStats, error) {
	episodeIDs := make([]uint, 0, len(rows))
	for _, row := range rows {
		episodeIDs = append(episodeIDs, row.EpisodeID)
	}
	infos, err := s.loadEpisodeInfos(episodeIDs)
	if err != nil {
		return nil, ExpertStats{}, err
	}
	peopleCache := map[uint]peopleView{}
	views := make([]AppearanceView, 0, len(rows))
	stats := ExpertStats{EpisodeCount: int64(len(rows))}
	for _, row := range rows {
		view := AppearanceView{
			ID:            row.ID,
			ExpertID:      row.ExpertID,
			EpisodeID:     row.EpisodeID,
			PersonID:      row.PersonID,
			Basis:         row.Basis,
			Status:        row.Status,
			AddedVia:      row.AddedVia,
			SourceVersion: row.SourceVersion,
		}
		info, exists := infos[row.EpisodeID]
		switch {
		case !exists || info.Deleted:
			view.Validity = AppearanceValidityEpisodeDeleted
			view.ValidityReason = "单集或节目已删除，旧证据不再可用"
		default:
			view.EpisodeTitle = info.Title
			view.PodcastID = info.PodcastID
			view.PodcastTitle = info.PodcastTitle
			if !info.PublishedAt.IsZero() {
				view.PublishedAt = info.PublishedAt.Format("2006-01-02")
			}
			pview, cached := peopleCache[row.EpisodeID]
			if !cached {
				pview = s.loadPeopleView(ctx, row.EpisodeID)
				peopleCache[row.EpisodeID] = pview
			}
			applyPeopleToView(&view, pview, row, ctx, s)
		}
		if view.Valid {
			stats.ValidCount++
		} else {
			stats.NeedsReviewCount++
		}
		views = append(views, view)
	}
	sort.SliceStable(views, func(i, j int) bool {
		a, b := infos[views[i].EpisodeID], infos[views[j].EpisodeID]
		if a.PublishedAt.Equal(b.PublishedAt) {
			return views[i].EpisodeID > views[j].EpisodeID
		}
		return a.PublishedAt.After(b.PublishedAt)
	})
	return views, stats, nil
}

// applyPeopleToView 按当前人物事实填充有效性、样本与计数。
func applyPeopleToView(v *AppearanceView, view peopleView, row models.ExpertAppearance, ctx Ctx, s *Service) {
	if !view.available {
		v.Validity = AppearanceValidityAttributionChanged
		v.ValidityReason = "人物事实暂不可用，待核对"
		return
	}
	person, known := view.people[row.PersonID]
	if !known {
		v.Validity = AppearanceValidityAttributionChanged
		v.ValidityReason = "该单集已无此人物的确认归属"
		return
	}
	v.PersonName = person.DisplayName
	v.Role = person.Role
	v.ConfirmedSpeech = person.ConfirmedSpeech
	v.PendingSpeech = person.PendingSpeech
	if view.excluded[row.PersonID] {
		v.Validity = AppearanceValidityExcluded
		v.ValidityReason = "该人物在此单集已被排除"
		return
	}
	if person.Status != personidentity.StatusConfirmed {
		v.Validity = AppearanceValidityAttributionChanged
		v.ValidityReason = "人物确认已失效，需重新核对"
		return
	}
	if row.SourceVersion != "" && view.version != "" && row.SourceVersion != view.version {
		v.Validity = AppearanceValidityVersionDrifted
		v.ValidityReason = "逐字稿已换版，发言按当前版本提供"
	} else {
		v.Validity = AppearanceValidityValid
	}
	v.Valid = true
	if samples, err := s.speechSamples(ctx, row.EpisodeID, row.PersonID); err == nil {
		v.Samples = samples
	}
}

// Update 修改档案资料。
func (s *Service) Update(ctx Ctx, expertID uint, request UpdateRequest) (ExpertDetail, error) {
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ExpertDetail{}, ErrExpertNotFound
		}
		return ExpertDetail{}, fmt.Errorf("experts: load expert: %w", err)
	}
	before := map[string]any{
		"display_name":        expert.DisplayName,
		"affiliation":         expert.Affiliation,
		"disambiguation_note": expert.DisambiguationNote,
	}
	var previousAliases []models.ExpertAlias
	if err := s.db.Where("expert_id = ?", expertID).Find(&previousAliases).Error; err != nil {
		return ExpertDetail{}, fmt.Errorf("experts: load aliases: %w", err)
	}
	beforeAliasList := make([]string, 0, len(previousAliases))
	for _, row := range previousAliases {
		beforeAliasList = append(beforeAliasList, row.Alias)
	}
	before["aliases"] = beforeAliasList

	changed := false
	summaryParts := []string{}
	if request.DisplayName != nil {
		name := strings.TrimSpace(*request.DisplayName)
		if name == "" || len([]rune(name)) > 200 {
			return ExpertDetail{}, fmt.Errorf("%w: 展示名不能为空且不超过 200 字", ErrInvalidExpertRequest)
		}
		if name != expert.DisplayName {
			expert.DisplayName = name
			changed = true
			summaryParts = append(summaryParts, "展示名")
		}
	}
	if request.Affiliation != nil {
		affiliation := strings.TrimSpace(*request.Affiliation)
		if len([]rune(affiliation)) > 255 {
			return ExpertDetail{}, fmt.Errorf("%w: 机构说明过长", ErrInvalidExpertRequest)
		}
		if affiliation != expert.Affiliation {
			expert.Affiliation = affiliation
			changed = true
			summaryParts = append(summaryParts, "机构说明")
		}
	}
	if request.DisambiguationNote != nil {
		note := strings.TrimSpace(*request.DisambiguationNote)
		if note != expert.DisambiguationNote {
			expert.DisambiguationNote = note
			changed = true
			summaryParts = append(summaryParts, "消歧说明")
		}
	}
	aliasesChanged := request.Aliases != nil
	newAliases := sanitizeAliases(request.Aliases)
	if aliasesChanged && !sameStringSet(beforeAliasList, newAliases) {
		changed = true
		summaryParts = append(summaryParts, "别名")
	}
	if !changed {
		return s.Get(ctx, expertID)
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&expert).Error; err != nil {
			return fmt.Errorf("experts: save expert: %w", err)
		}
		if aliasesChanged {
			if err := replaceAliases(tx, expertID, newAliases); err != nil {
				return err
			}
		}
		payload, _ := json.Marshal(map[string]any{"before": before})
		summary := "修改档案资料"
		if len(summaryParts) > 0 {
			summary = "修改" + strings.Join(summaryParts, "、")
		}
		return recordOperation(tx, expertID, models.ExpertOperationUpdateProfile, summary, string(payload))
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	return s.Get(ctx, expertID)
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := map[string]int{}
	for _, value := range a {
		set[value]++
	}
	for _, value := range b {
		set[value]--
		if set[value] < 0 {
			return false
		}
	}
	return true
}

// SetStatus 暂停或恢复追踪。
func (s *Service) SetStatus(ctx Ctx, expertID uint, status string) (ExpertDetail, error) {
	if status != models.ExpertStatusActive && status != models.ExpertStatusPaused {
		return ExpertDetail{}, fmt.Errorf("%w: 未知状态", ErrInvalidExpertRequest)
	}
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ExpertDetail{}, ErrExpertNotFound
		}
		return ExpertDetail{}, fmt.Errorf("experts: load expert: %w", err)
	}
	if expert.Status == status {
		return s.Get(ctx, expertID)
	}
	previous := expert.Status
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Expert{}).Where("id = ?", expertID).Update("status", status).Error; err != nil {
			return fmt.Errorf("experts: set status: %w", err)
		}
		payload, _ := json.Marshal(map[string]any{"before": previous, "after": status})
		label := "暂停追踪"
		if status == models.ExpertStatusActive {
			label = "恢复追踪"
		}
		return recordOperation(tx, expertID, models.ExpertOperationSetStatus, label, string(payload))
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	return s.Get(ctx, expertID)
}

// AddAppearances 给已有档案追加出场。已在自身档案的配对幂等跳过；被其他档案持有的配对冲突。
func (s *Service) AddAppearances(ctx Ctx, expertID uint, seeds []AppearanceSeed) (ExpertDetail, error) {
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ExpertDetail{}, ErrExpertNotFound
		}
		return ExpertDetail{}, fmt.Errorf("experts: load expert: %w", err)
	}
	clean, waiting, err := splitForReview(seeds, false)
	if err != nil {
		return ExpertDetail{}, err
	}
	if len(clean) == 0 && len(waiting) == 0 {
		return ExpertDetail{}, fmt.Errorf("%w: 未选定任何出场", ErrInvalidExpertRequest)
	}
	holders, err := s.holdersForPairs(ctx, clean)
	if err != nil {
		return ExpertDetail{}, err
	}
	pending := make([]AppearanceSeed, 0, len(clean))
	for _, seed := range clean {
		holder := holders[pairKey(seed.EpisodeID, seed.PersonID)]
		if holder == nil {
			pending = append(pending, seed)
			continue
		}
		if holder.ID != expertID {
			return ExpertDetail{}, fmt.Errorf("%w: 出场已被档案「%s」关联，请先合并或拆分", ErrExpertConflict, holder.DisplayName)
		}
	}
	if len(pending) == 0 && len(clean) > 0 {
		err := s.verifyPendingRetry(ctx, expertID, waiting)
		if err == nil {
			return s.Get(ctx, expertID)
		}
		// 用户明确追加到本档案时，允许重新核对后只保存尚未提交的待办。
		if !errors.Is(err, ErrExpertConflict) {
			return ExpertDetail{}, err
		}
		if _, e := s.validateSeeds(ctx, waiting, expertID); e != nil {
			return ExpertDetail{}, err
		}
	}
	var previews []SeedPreview
	if len(pending) > 0 {
		previews, err = s.validateSeeds(ctx, pending, expertID)
		if err != nil {
			return ExpertDetail{}, err
		}
		// 追加时参照是整个目标档案，所有新出场应提供与档案绑定的核对版本。
		for _, seed := range pending {
			if seed.Reviewed == "" {
				return ExpertDetail{}, fmt.Errorf("%w: 请重新核对追加出场与目标身份", ErrInvalidExpertRequest)
			}
			var count int64
			if err := s.db.Model(&models.ExpertAppearance{}).Where("expert_id=? AND episode_id=? AND status=?", expertID, seed.EpisodeID, models.ExpertAppearanceActive).Count(&count).Error; err != nil {
				return ExpertDetail{}, err
			}
			if count > 0 {
				return ExpertDetail{}, fmt.Errorf("%w: 本集已关联其他发言人，请先核对", ErrExpertConflict)
			}
		}
	}
	// 版本读取必须在事务外（人物模块自带事务；pool=1 时事务内取连接会死锁）。
	held, err := s.prepareReview(ctx, waiting, expertID, pending)
	if err != nil {
		return ExpertDetail{}, err
	}
	versions := map[uint]string{}
	for _, row := range previews {
		versions[row.EpisodeID] = row.source
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if len(previews) > 0 || len(held.rows) > 0 {
			digest, err := reviewTarget(tx, expertID)
			if err != nil {
				return err
			}
			for _, group := range [][]SeedPreview{previews, held.rows} {
				for _, row := range group {
					if row.targetRevision != digest {
						return ErrSourcesChanged
					}
				}
			}
		}
		if err := recheckSelected(tx, previews, expertID); err != nil {
			return err
		}
		for _, seed := range pending {
			if err := tx.Create(&models.ExpertAppearance{
				ExpertID:      expertID,
				EpisodeID:     seed.EpisodeID,
				PersonID:      seed.PersonID,
				SourceVersion: versions[seed.EpisodeID],
				Basis:         models.ExpertBasisUserConfirmed,
				Status:        models.ExpertAppearanceActive,
				AddedVia:      "expert_list",
			}).Error; err != nil {
				return fmt.Errorf("experts: add appearance: %w", err)
			}
		}
		if err := s.queueReview(ctx, tx, expertID, held); err != nil {
			return err
		}
		if len(pending) == 0 {
			return nil
		}
		payload, _ := json.Marshal(map[string]any{"seeds": pending})
		return recordOperation(tx, expertID, models.ExpertOperationAddAppearances,
			fmt.Sprintf("新增 %d 个出场关联", len(pending)), string(payload))
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	return s.Get(ctx, expertID)
}

// RemoveAppearance 移出一个出场（保留撤销记录）。
func (s *Service) RemoveAppearance(ctx Ctx, expertID uint, appearanceID uint, reason string) (ExpertDetail, error) {
	var row models.ExpertAppearance
	err := s.db.Where("id = ? AND expert_id = ? AND status = ?", appearanceID, expertID, models.ExpertAppearanceActive).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ExpertDetail{}, ErrExpertNotFound
		}
		return ExpertDetail{}, fmt.Errorf("experts: load appearance: %w", err)
	}
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) > 255 {
		return ExpertDetail{}, fmt.Errorf("%w: 原因过长", ErrInvalidExpertRequest)
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.ExpertAppearance{}).Where("id = ?", row.ID).Updates(map[string]any{
			"status":           models.ExpertAppearanceWithdrawn,
			"withdrawn_reason": reason,
		}).Error; err != nil {
			return fmt.Errorf("experts: withdraw appearance: %w", err)
		}
		payload, _ := json.Marshal(map[string]any{"appearance_id": row.ID})
		summary := "移出一个出场"
		if reason != "" {
			summary = "移出一个出场（" + reason + "）"
		}
		return recordOperation(tx, expertID, models.ExpertOperationRemoveAppearance, summary, string(payload))
	})
	if err != nil {
		return ExpertDetail{}, err
	}
	return s.Get(ctx, expertID)
}

// Delete 删除档案。只删除档案与出场关联；原节目、人物确认与发言归属全部保留。
func (s *Service) Delete(ctx Ctx, expertID uint) error {
	var expert models.Expert
	if err := s.db.First(&expert, expertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrExpertNotFound
		}
		return fmt.Errorf("experts: load expert: %w", err)
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := clearExpertData(tx, expertID); err != nil {
			return err
		}
		if err := tx.Delete(&expert).Error; err != nil {
			return fmt.Errorf("experts: delete expert: %w", err)
		}
		if err := tx.Where("expert_id = ?", expertID).Delete(&models.ExpertAppearance{}).Error; err != nil {
			return fmt.Errorf("experts: delete appearances: %w", err)
		}
		payload, _ := json.Marshal(map[string]any{"expert_id": expertID})
		return recordOperation(tx, expertID, models.ExpertOperationDelete,
			fmt.Sprintf("删除档案「%s」", expert.DisplayName), string(payload))
	})
}

// ExpertForPerson 查询持有该出场（单集, 人物）的生效档案（人物面板与单集 @ 使用）。
// 人物模块允许同一人物编号跨集复用，因此带 episodeID 时必须按精确配对查询。
func (s *Service) ExpertForPerson(ctx Ctx, personID uint, episodeID uint) (*ExpertRef, error) {
	_ = ctx
	if episodeID > 0 {
		return s.holderForPair(ctx, episodeID, personID)
	}
	var row models.ExpertAppearance
	err := s.db.Where("person_id = ? AND status = ?", personID, models.ExpertAppearanceActive).
		Order("updated_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("experts: find by person: %w", err)
	}
	var expert models.Expert
	if err := s.db.First(&expert, row.ExpertID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("experts: load expert: %w", err)
	}
	return &ExpertRef{ID: expert.ID, DisplayName: expert.DisplayName, Affiliation: expert.Affiliation}, nil
}

// Permanent deletion, unlike a reversible merge, also forgets private history.
func expertDependentRecords() []any {
	return []any{&models.ExpertChatWorkspace{}, &models.ExpertTracking{}, &models.ExpertPublicSource{}, &models.ExpertPublicCheck{}, &models.ExpertStatement{}, &models.ExpertCareerEvent{}, &models.ExpertExtraction{}}
}

func clearExpertData(tx *gorm.DB, id uint) error {
	for _, row := range expertDependentRecords() {
		if err := tx.Unscoped().Where("expert_id=?", id).Delete(row).Error; err != nil {
			return err
		}
	}
	return nil
}
