package experts

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

type countingPeopleSource struct {
	PeopleSource
	listCalls   int
	speechCalls int
}

func (c *countingPeopleSource) ListEpisodePeople(ctx Ctx, episodeID uint) (pi.EpisodePeople, error) {
	c.listCalls++
	return c.PeopleSource.ListEpisodePeople(ctx, episodeID)
}

func (c *countingPeopleSource) ReliableSpeech(ctx Ctx, episodeID, personID uint) ([]pi.AttributionFact, error) {
	c.speechCalls++
	return c.PeopleSource.ReliableSpeech(ctx, episodeID, personID)
}

func setupRealDiscoveryEnv(t *testing.T) (*gorm.DB, *Service, *pi.Service) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:disc_perf_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, database.ApplyMigrations(db))
	peopleSvc, err := pi.NewService(db, nil)
	require.NoError(t, err)
	svc, err := NewService(db, TrackingPeople(db, peopleSvc))
	require.NoError(t, err)
	return db, svc, peopleSvc
}

func seedConfirmedEpisode(t *testing.T, db *gorm.DB, podcastID uint, title string, pub time.Time, person models.Person, role string, quotes ...string) (models.Episode, string) {
	t.Helper()
	ep := models.Episode{
		PodcastID:     podcastID,
		Title:         title,
		GUID:          fmt.Sprintf("guid-%s-%d", title, time.Now().UnixNano()),
		PublishedDate: pub,
	}
	require.NoError(t, db.Create(&ep).Error)
	art := models.EpisodeArtifactSet{
		EpisodeID:        ep.ID,
		RunID:            ep.ID*10 + 1,
		PipelineVersion:  "v1",
		RootPath:         "/tmp",
		ManifestPath:     "manifest.json",
		ManifestSHA256:   fmt.Sprintf("%064x", ep.ID),
		TranscriptSHA256: fmt.Sprintf("%064x", ep.ID),
		NotesSHA256:      fmt.Sprintf("%064x", ep.ID),
		IsCurrent:        true,
		CreatedAt:        time.Now(),
	}
	require.NoError(t, db.Create(&art).Error)
	version := fmt.Sprintf("artifact-%d", art.ID)
	require.NoError(t, db.Create(&models.EpisodeAppearance{
		EpisodeID:     ep.ID,
		PersonID:      person.ID,
		SourceVersion: version,
		Role:          role,
		Status:        pi.StatusConfirmed,
		EvidenceKind:  "user_confirmation",
	}).Error)
	pid := person.ID
	require.NoError(t, db.Create(&models.PersonUserConfirmation{
		EpisodeID:     ep.ID,
		Kind:          models.PersonConfirmationKindName,
		PersonID:      &pid,
		SourceVersion: version,
		DisplayName:   person.DisplayName,
		Status:        pi.StatusConfirmed,
	}).Error)
	for i, text := range quotes {
		order := i + 1
		require.NoError(t, db.Create(&models.SpeechAttribution{
			EpisodeID:     ep.ID,
			PersonID:      &pid,
			SourceKind:    pi.SourceTranscript,
			SourceVersion: version,
			FragmentOrder: order,
			SpeakerLabel:  "S1",
			StartMS:       int64(order * 10000),
			Text:          text,
			Status:        pi.StatusConfirmed,
		}).Error)
		zero := uint(0)
		require.NoError(t, db.Create(&models.PersonUserConfirmation{
			EpisodeID:        ep.ID,
			Kind:             models.PersonConfirmationKindAttribution,
			PersonID:         &zero,
			SourceKind:       pi.SourceTranscript,
			SourceVersion:    version,
			FragmentOrder:    order,
			SourceText:       text,
			SpeakerLabel:     "S1",
			AssignedPersonID: &pid,
			Status:           pi.StatusConfirmed,
		}).Error)
	}
	return ep, version
}

// #971: 找节目按发布时间与编号稳定分页，区分未知总数和零条，使用联合索引无临时排序。
func TestDiscoveryEpisodePaginationSkipTotalAndIndexPlan(t *testing.T) {
	db, svc, _ := setupRealDiscoveryEnv(t)
	ctx := context.Background()

	activeShow := models.Podcast{Title: "有效节目", XYZID: "xyz-p1", FeedURL: "https://example.com/p1.xml", CoverURL: "https://img.example/cover.jpg"}
	deletedShow := models.Podcast{Title: "已删节目", XYZID: "xyz-p2", FeedURL: "https://example.com/p2.xml"}
	require.NoError(t, db.Create(&activeShow).Error)
	require.NoError(t, db.Create(&deletedShow).Error)
	require.NoError(t, db.Delete(&deletedShow).Error)

	// 0 episodes boundary.
	emptyRes, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", SkipTotal: true})
	require.NoError(t, err)
	require.Empty(t, emptyRes.Items)
	require.EqualValues(t, 0, emptyRes.Total)
	require.True(t, emptyRes.TotalKnown)
	require.False(t, emptyRes.HasMore)

	// Verify EXPLAIN QUERY PLAN uses composite index without TEMP B-TREE.
	type planRow struct {
		Detail string `gorm:"column:detail"`
	}
	var plan []planRow
	require.NoError(t, db.Raw(`EXPLAIN QUERY PLAN
		SELECT e.id FROM episodes e
		JOIN podcasts p ON p.id=e.podcast_id AND p.deleted_at IS NULL
		LEFT JOIN episode_artifact_sets v ON v.episode_id=e.id AND v.is_current=1 AND length(v.transcript_sha256)=64
		WHERE e.deleted_at IS NULL
		ORDER BY e.published_date DESC, e.id DESC LIMIT 13 OFFSET 0`).Scan(&plan).Error)
	usedIndex := false
	usedTempBTree := false
	for _, row := range plan {
		if contains := row.Detail; contains != "" {
			if row.Detail != "" && (len(row.Detail) > 0) {
				if indexOf(row.Detail, models.EpisodePublishedOrderIndexName) >= 0 {
					usedIndex = true
				}
				if indexOf(row.Detail, "TEMP B-TREE") >= 0 {
					usedTempBTree = true
				}
			}
		}
	}
	require.True(t, usedIndex, "expected query plan to use %s, got %+v", models.EpisodePublishedOrderIndexName, plan)
	require.False(t, usedTempBTree, "expected no TEMP B-TREE, got %+v", plan)

	// 1 episode boundary.
	sameDay := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	ep1 := models.Episode{PodcastID: activeShow.ID, Title: "首集", GUID: "g-1", PublishedDate: sameDay}
	require.NoError(t, db.Create(&ep1).Error)
	oneRes, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", SkipTotal: true})
	require.NoError(t, err)
	require.Len(t, oneRes.Items, 1)
	require.EqualValues(t, 1, oneRes.Total)
	require.True(t, oneRes.TotalKnown)
	require.False(t, oneRes.HasMore)
	require.Equal(t, activeShow.ID, oneRes.Items[0].PodcastID)
	require.Equal(t, "https://img.example/cover.jpg", oneRes.Items[0].CoverURL)

	// Add 11 more -> exactly 12 active episodes (covering same-day and missing date).
	for i := 2; i <= 11; i++ {
		require.NoError(t, db.Create(&models.Episode{PodcastID: activeShow.ID, Title: fmt.Sprintf("同日-%d", i), GUID: fmt.Sprintf("g-%d", i), PublishedDate: sameDay}).Error)
	}
	missingDateEp := models.Episode{PodcastID: activeShow.ID, Title: "缺日期", GUID: "g-zero"}
	require.NoError(t, db.Create(&missingDateEp).Error)
	// Deleted episode & episode under deleted podcast must be excluded.
	deletedEp := models.Episode{PodcastID: activeShow.ID, Title: "已删单集", GUID: "g-del", PublishedDate: sameDay.Add(time.Hour)}
	require.NoError(t, db.Create(&deletedEp).Error)
	require.NoError(t, db.Delete(&deletedEp).Error)
	underDeletedShow := models.Episode{PodcastID: deletedShow.ID, Title: "已删节目单集", GUID: "g-del-show", PublishedDate: sameDay.Add(2 * time.Hour)}
	require.NoError(t, db.Create(&underDeletedShow).Error)

	twelveRes, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", SkipTotal: true})
	require.NoError(t, err)
	require.Len(t, twelveRes.Items, 12)
	require.EqualValues(t, 12, twelveRes.Total)
	require.True(t, twelveRes.TotalKnown)
	require.False(t, twelveRes.HasMore)

	// Add 13th active episode -> page 1 has unknown total & has_more=true; page 2 reveals exact total 13.
	newest := models.Episode{PodcastID: activeShow.ID, Title: "最新集", GUID: "g-13", PublishedDate: sameDay.Add(24 * time.Hour)}
	require.NoError(t, db.Create(&newest).Error)

	p1Fast, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", Limit: 13, SkipTotal: true, Offset: 0})
	require.NoError(t, err)
	p1Exact, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Offset: 0})
	require.NoError(t, err)
	require.Len(t, p1Fast.Items, 12)
	require.EqualValues(t, -1, p1Fast.Total)
	require.False(t, p1Fast.TotalKnown)
	require.True(t, p1Fast.HasMore)
	require.EqualValues(t, 13, p1Exact.Total)
	require.True(t, p1Exact.TotalKnown)
	require.True(t, p1Exact.HasMore)
	for i := range p1Fast.Items {
		require.Equal(t, p1Exact.Items[i].ID, p1Fast.Items[i].ID)
	}

	p2Fast, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", SkipTotal: true, Offset: 12})
	require.NoError(t, err)
	require.Len(t, p2Fast.Items, 1)
	require.Equal(t, missingDateEp.ID, p2Fast.Items[0].ID)
	require.Equal(t, "", p2Fast.Items[0].Date)
	require.EqualValues(t, 13, p2Fast.Total)
	require.True(t, p2Fast.TotalKnown)
	require.False(t, p2Fast.HasMore)

	// Out-of-range page with SkipTotal returns empty + unknown total (no fake 0).
	p3Fast, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", SkipTotal: true, Offset: 24})
	require.NoError(t, err)
	require.Empty(t, p3Fast.Items)
	require.EqualValues(t, -1, p3Fast.Total)
	require.False(t, p3Fast.TotalKnown)
	require.False(t, p3Fast.HasMore)

	// No duplicates / gaps across pages, and deleted episodes excluded.
	seen := map[uint]bool{}
	for _, row := range append(p1Fast.Items, p2Fast.Items...) {
		require.NotEqual(t, deletedEp.ID, row.ID)
		require.NotEqual(t, underDeletedShow.ID, row.ID)
		require.False(t, seen[row.ID])
		seen[row.ID] = true
	}
	require.Len(t, seen, 13)
}

func indexOf(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// #973: 最近出场先取 4 集，按需补齐 2 集到 6 集，顺序稳定、无重复、支持 0/<4/4/5/6/>6 与无确认人物回退。
func TestDiscoveryRecentFourAndSixTopUp(t *testing.T) {
	db, svc, _ := setupRealDiscoveryEnv(t)
	ctx := context.Background()

	show := models.Podcast{Title: "近期节目", XYZID: "xyz-recent", FeedURL: "https://example.com/recent.xml"}
	require.NoError(t, db.Create(&show).Error)
	person := models.Person{StableKey: "p-recent", DisplayName: "林远", IdentityNote: "研究员"}
	require.NoError(t, db.Create(&person).Error)

	baseQuery := DiscoveryQuery{Mode: "episode", Detail: "summary", Limit: 4, SkipTotal: true, Transcript: "yes", Confirmed: "yes"}

	// 0 confirmed episodes -> fallback to confirmed="" returns transcribed episodes without confirmed speakers.
	noSpeakerEp := models.Episode{PodcastID: show.ID, Title: "无确认发言人", GUID: "g-no-spk", PublishedDate: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)}
	require.NoError(t, db.Create(&noSpeakerEp).Error)
	require.NoError(t, db.Create(&models.EpisodeArtifactSet{
		EpisodeID: noSpeakerEp.ID, RunID: 9001, PipelineVersion: "v1", RootPath: "/tmp",
		ManifestPath: "manifest.json", ManifestSHA256: fmt.Sprintf("%064x", 9001),
		TranscriptSHA256: fmt.Sprintf("%064x", 9001), NotesSHA256: fmt.Sprintf("%064x", 9001),
		IsCurrent: true, CreatedAt: time.Now(),
	}).Error)

	zeroRes, err := svc.Discover(ctx, baseQuery)
	require.NoError(t, err)
	require.Empty(t, zeroRes.Items)
	require.False(t, zeroRes.HasMore)

	fallbackRes, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", Limit: 4, SkipTotal: true, Transcript: "yes", Confirmed: ""})
	require.NoError(t, err)
	require.Len(t, fallbackRes.Items, 1)
	require.Equal(t, noSpeakerEp.ID, fallbackRes.Items[0].ID)
	require.Empty(t, fallbackRes.Items[0].People)

	// Seed 7 confirmed episodes and verify 2 (<4), 4, 5, 6, 7 boundaries.
	var createdIDs []uint
	for i := 1; i <= 7; i++ {
		ep, _ := seedConfirmedEpisode(t, db, show.ID, fmt.Sprintf("出场-%d", i), time.Date(2026, 8, i, 10, 0, 0, 0, time.UTC), person, pi.RoleGuest, fmt.Sprintf("第%d集发言。", i))
		createdIDs = append(createdIDs, ep.ID)

		if i == 2 || i == 4 || i == 5 || i == 6 || i == 7 {
			first, err := svc.Discover(ctx, baseQuery)
			require.NoError(t, err)
			expectedFirst := min(i, 4)
			require.Len(t, first.Items, expectedFirst, "total=%d", i)
			require.Equal(t, i > 4, first.HasMore, "total=%d", i)
			if i > 4 {
				topUp, err := svc.Discover(ctx, DiscoveryQuery{Mode: "episode", Detail: "summary", Limit: 2, Offset: 4, SkipTotal: true, Transcript: "yes", Confirmed: "yes"})
				require.NoError(t, err)
				expectedTopUp := min(i-4, 2)
				require.Len(t, topUp.Items, expectedTopUp, "total=%d", i)
				require.Equal(t, i > 6, topUp.HasMore, "total=%d", i)
				// Combined order strictly descending and deduplicated.
				combined := append(first.Items, topUp.Items...)
				seen := map[uint]bool{}
				for idx, row := range combined {
					require.Equal(t, createdIDs[i-1-idx], row.ID, "order mismatch at total=%d idx=%d", i, idx)
					require.False(t, seen[row.ID])
					seen[row.ID] = true
					require.Len(t, row.People, 1)
					require.True(t, row.People[0].SamplesDeferred)
					require.Empty(t, row.People[0].Samples)
					require.Equal(t, 1, row.People[0].ConfirmedSpeech)
				}
			}
		}
	}
}

// #972 & #974: 摘要延迟原话、单请求复用、跨目标隔离、找人物收窄及失效证据立即退出详情与两处问答。
func TestDiscoverySummaryNarrowingReuseAndInvalidationAcrossQA(t *testing.T) {
	db, svc, _ := setupRealDiscoveryEnv(t)
	ctx := context.Background()

	show := models.Podcast{Title: "前沿播客", XYZID: "xyz-narrow", FeedURL: "https://example.com/narrow.xml"}
	require.NoError(t, db.Create(&show).Error)

	// Two distinct same-name people + alias + mention-only episode.
	p1 := models.Person{StableKey: "li-1", DisplayName: "李四", IdentityNote: "青木实验室"}
	p2 := models.Person{StableKey: "li-2", DisplayName: "李四", IdentityNote: "海风资本"}
	pHost := models.Person{StableKey: "wang-1", DisplayName: "王五", IdentityNote: "主持人"}
	require.NoError(t, db.Create(&p1).Error)
	require.NoError(t, db.Create(&p2).Error)
	require.NoError(t, db.Create(&pHost).Error)
	require.NoError(t, db.Create(&models.PersonAlias{PersonID: p1.ID, Alias: "小李"}).Error)

	ep1, v1 := seedConfirmedEpisode(t, db, show.ID, "第一集-青木", time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC), p1, pi.RoleGuest, "我是李四，来自青木实验室。我们坚持长期主义。")
	// Add host to ep1 as well (multi-speaker episode).
	hostID := pHost.ID
	require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: ep1.ID, PersonID: pHost.ID, SourceVersion: v1, Role: pi.RoleHost, Status: pi.StatusConfirmed, EvidenceKind: "user_confirmation"}).Error)
	require.NoError(t, db.Create(&models.PersonUserConfirmation{EpisodeID: ep1.ID, Kind: models.PersonConfirmationKindName, PersonID: &hostID, SourceVersion: v1, Status: pi.StatusConfirmed}).Error)

	ep2, _ := seedConfirmedEpisode(t, db, show.ID, "第二集-海风", time.Date(2026, 8, 11, 0, 0, 0, 0, time.UTC), p2, pi.RoleGuest, "我是李四，在海风资本负责早起投资。")
	ep3, _ := seedConfirmedEpisode(t, db, show.ID, "第三集-青木续集", time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC), p1, pi.RoleGuest, "我是李四，来自青木实验室。今年重点关注算力效率。")

	// Mention-only episode: show_notes + transcript mention "李四", but only 王五 is confirmed.
	epMention, vMention := seedConfirmedEpisode(t, db, show.ID, "第四集-仅提及", time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC), pHost, pi.RoleHost, "今天我们来聊聊李四在别处提出的观点。")
	require.NoError(t, db.Model(&models.Episode{}).Where("id = ?", epMention.ID).Update("show_notes", "本集提及李四").Error)
	require.NoError(t, db.Create(&models.ContentSearchFragment{EpisodeID: epMention.ID, SourceVersion: vMention, SourceKind: pi.SourceTranscript, FragmentOrder: 1, StartMS: 10000, Text: "今天我们来聊聊李四在别处提出的观点。", Current: true}).Error)

	// 1. Find People by name returns ep3, ep2, ep1 (NOT epMention), keeping distinct same-name person IDs separate.
	byName, err := svc.Discover(ctx, DiscoveryQuery{Mode: "person", Query: "李四", Detail: "summary", SkipTotal: true})
	require.NoError(t, err)
	require.Len(t, byName.Items, 3)
	require.Equal(t, []uint{ep3.ID, ep2.ID, ep1.ID}, []uint{byName.Items[0].ID, byName.Items[1].ID, byName.Items[2].ID})
	// Multi-speaker ep1 only returns matching speaker 李四 when querying "李四".
	require.Len(t, byName.Items[2].People, 1)
	require.Equal(t, p1.ID, byName.Items[2].People[0].PersonID)
	require.Equal(t, p2.ID, byName.Items[1].People[0].PersonID)
	require.True(t, byName.Items[2].People[0].SamplesDeferred)
	require.Empty(t, byName.Items[2].People[0].Samples)
	require.Equal(t, 1, byName.Items[2].People[0].ConfirmedSpeech)
	require.Equal(t, v1, byName.Items[2].People[0].SourceVersion)

	// 2. Find People by alias returns only p1's episodes (ep3, ep1).
	byAlias, err := svc.Discover(ctx, DiscoveryQuery{Mode: "person", Query: "小李", Detail: "summary", SkipTotal: true})
	require.NoError(t, err)
	require.Len(t, byAlias.Items, 2)
	require.Equal(t, []uint{ep3.ID, ep1.ID}, []uint{byAlias.Items[0].ID, byAlias.Items[1].ID})

	// 3. Content mode finds epMention with accurate confirmed speaker (王五) even in summary mode!
	byContent, err := svc.Discover(ctx, DiscoveryQuery{Mode: "content", Query: "李四", Detail: "summary", SkipTotal: true})
	require.NoError(t, err)
	require.Len(t, byContent.Items, 1)
	require.Equal(t, epMention.ID, byContent.Items[0].ID)
	require.Equal(t, pHost.ID, byContent.Items[0].Speaker)

	// 4. Single-request reuse in PreviewSeeds: 2 people on same episode calls ListEpisodePeople once.
	counter := &countingPeopleSource{PeopleSource: svc.people}
	countingSvc, err := NewService(db, counter)
	require.NoError(t, err)
	pairPreviews, err := countingSvc.PreviewSeeds(ctx, []AppearanceSeed{
		{EpisodeID: ep1.ID, PersonID: p1.ID},
		{EpisodeID: ep1.ID, PersonID: pHost.ID},
	})
	require.NoError(t, err)
	require.Len(t, pairPreviews, 2)
	require.Equal(t, 1, counter.listCalls, "same episode in one PreviewSeeds request must reuse ListEpisodePeople")
	require.NotEmpty(t, pairPreviews[0].Samples)
	require.Equal(t, v1, pairPreviews[0].SourceVersion)

	// 5. Create expert (ep1), append (ep3), verify cross-target isolation, then exclude/withdraw -> Q&A immediately drops evidence.
	expertA, err := svc.Create(ctx, CreateRequest{
		DisplayName: "李四（青木）",
		Appearances: []AppearanceSeed{{EpisodeID: ep1.ID, PersonID: p1.ID}},
	})
	require.NoError(t, err)
	expertB, err := svc.Create(ctx, CreateRequest{
		DisplayName: "李四（海风）",
		Appearances: []AppearanceSeed{{EpisodeID: ep2.ID, PersonID: p2.ID}},
	})
	require.NoError(t, err)

	// Preview ep3 for target A vs target B must have distinct target-bound revisions.
	prevForA, err := svc.PreviewSeeds(ctx, []AppearanceSeed{{PreviewTarget: expertA.ID, EpisodeID: ep3.ID, PersonID: p1.ID}})
	require.NoError(t, err)
	prevForB, err := svc.PreviewSeeds(ctx, []AppearanceSeed{{PreviewTarget: expertB.ID, EpisodeID: ep3.ID, PersonID: p1.ID}})
	require.NoError(t, err)
	require.NotEqual(t, prevForA[0].Revision, prevForB[0].Revision)

	// Append ep3 to expertA using A's reviewed revision.
	_, err = svc.AddAppearances(ctx, expertA.ID, []AppearanceSeed{{EpisodeID: ep3.ID, PersonID: p1.ID, Reviewed: prevForA[0].Revision}})
	require.NoError(t, err)

	// Both Expert Chat (ChatSources) and Episode Copilot @person (PersonaSources) see ep1 and ep3.
	chatSrcs, err := svc.ChatSources(ctx, expertA.ID, "算力效率", "", 0, time.Time{})
	require.NoError(t, err)
	require.Len(t, chatSrcs, 2)
	personaSrcs, err := svc.PersonaSources(ctx, expertA.ID, "算力效率", 0)
	require.NoError(t, err)
	require.Len(t, personaSrcs, 2)

	// Manually exclude p1 from ep3 -> must immediately exit Discover(person), detail validity, and BOTH Q&A paths.
	require.NoError(t, db.Create(&models.PersonAppearanceOverride{EpisodeID: ep3.ID, PersonID: p1.ID, Excluded: true, UpdatedAt: time.Now()}).Error)

	afterExclude, err := svc.Discover(ctx, DiscoveryQuery{Mode: "person", Query: "小李", Detail: "summary", SkipTotal: true})
	require.NoError(t, err)
	require.Len(t, afterExclude.Items, 1)
	require.Equal(t, ep1.ID, afterExclude.Items[0].ID)

	detailAfter, err := svc.Get(ctx, expertA.ID)
	require.NoError(t, err)
	for _, app := range detailAfter.Appearances {
		if app.EpisodeID == ep3.ID {
			require.False(t, app.Valid)
			require.Contains(t, []string{AppearanceValidityExcluded, AppearanceValidityAttributionChanged}, app.Validity)
			require.Empty(t, app.Samples)
		}
	}

	chatAfter, err := svc.ChatSources(ctx, expertA.ID, "算力效率", "", 0, time.Time{})
	require.NoError(t, err)
	for _, src := range chatAfter {
		require.NotEqual(t, ep3.ID, src.EpisodeID)
	}
	personaAfter, err := svc.PersonaSources(ctx, expertA.ID, "算力效率", 0)
	require.NoError(t, err)
	for _, src := range personaAfter {
		require.NotEqual(t, ep3.ID, src.EpisodeID)
	}
	require.False(t, svc.ChatSourcesCurrent(ctx, expertA.ID, chatSrcs))
}

type failedSpeechSource struct{ PeopleSource }

func (failedSpeechSource) ReliableSpeech(context.Context, uint, uint) ([]pi.AttributionFact, error) {
	return nil, context.DeadlineExceeded
}

func TestDiscoveryPreviewReadFailureAndSourceDrift(t *testing.T) {
	env := setup(t)
	env.seedEpisode(t, 2, "artifact-1", personView(3, "李四", pi.StatusConfirmed, 1, 0))
	env.svc.people = failedSpeechSource{env.svc.people}
	ctx := context.Background()
	_, err := env.svc.PreviewSeeds(ctx, []AppearanceSeed{{EpisodeID: 2, PersonID: 3}})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	rows := []DiscoveryEpisode{{ID: 2, Transcript: true, Source: "artifact-2"}}
	err = env.svc.populateDiscoverySummaries(ctx, DiscoveryQuery{Mode: "episode"}, "", rows)
	require.ErrorIs(t, err, ErrSourcesChanged)
	require.Empty(t, rows[0].People)
}
