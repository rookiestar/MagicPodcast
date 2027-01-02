package personidentity

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"magicpodcast/internal/models"
)

func TestListEpisodesPeopleSummaryAndReliableSpeechMatchFullRead(t *testing.T) {
	db := openPersonIdentityDB(t)
	svc, err := NewService(db, nil)
	require.NoError(t, err)
	ctx := context.Background()

	podcast := models.Podcast{Title: "深度对谈", XYZID: "xyz-sum-1", FeedURL: "https://example.com/sum1.xml"}
	require.NoError(t, db.Create(&podcast).Error)
	ep1 := models.Episode{PodcastID: podcast.ID, Title: "第一集", GUID: "guid-sum-1", PublishedDate: time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)}
	ep2 := models.Episode{PodcastID: podcast.ID, Title: "第二集", GUID: "guid-sum-2", PublishedDate: time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)}
	require.NoError(t, db.Create(&ep1).Error)
	require.NoError(t, db.Create(&ep2).Error)

	mkArtifact := func(epID uint, runKey string, sha string, current bool) models.EpisodeArtifactSet {
		run := models.EpisodeProcessingRun{
			EpisodeID: epID, TriggerSource: "manual", Status: "completed",
			PipelineVersion: "v1", ProcessingKey: runKey, AudioDigest: sha,
			RetryDeadlineAt: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		require.NoError(t, db.Create(&run).Error)
		art := models.EpisodeArtifactSet{
			EpisodeID: epID, RunID: run.ID, PipelineVersion: "v1",
			RootPath: "/tmp/" + runKey, ManifestPath: "manifest.json", ManifestSHA256: sha,
			TranscriptSHA256: sha, NotesSHA256: sha, IsCurrent: current, CreatedAt: time.Now(),
		}
		require.NoError(t, db.Create(&art).Error)
		return art
	}
	art1 := mkArtifact(ep1.ID, "r1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", true)
	_ = mkArtifact(ep2.ID, "r2-old", "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", false)
	_ = mkArtifact(ep2.ID, "r2-cur", "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", true)
	v1 := currentAttributionVersion(db, ep1.ID, SourceTranscript)
	_ = art1
	v2 := currentAttributionVersion(db, ep2.ID, SourceTranscript)
	v2Old := "artifact-old"

	pHost := models.Person{StableKey: "host-1", DisplayName: "王主持", IdentityNote: "常驻主播"}
	pGuest := models.Person{StableKey: "guest-1", DisplayName: "李嘉宾", IdentityNote: "青木实验室"}
	pExcluded := models.Person{StableKey: "excl-1", DisplayName: "赵排除", IdentityNote: "误识别"}
	pPending := models.Person{StableKey: "pend-1", DisplayName: "周待定"}
	require.NoError(t, db.Create(&pHost).Error)
	require.NoError(t, db.Create(&pGuest).Error)
	require.NoError(t, db.Create(&pExcluded).Error)
	require.NoError(t, db.Create(&pPending).Error)
	require.NoError(t, db.Create(&models.PersonAlias{PersonID: pGuest.ID, Alias: "小李"}).Error)
	require.NoError(t, db.Create(&models.PersonAlias{PersonID: pGuest.ID, Alias: "Lee"}).Error)

	// Episode 1: host confirmed with role override, guest confirmed with 2 confirmed + 1 pending fragments, excluded person, unconfirmed pending person.
	require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: ep1.ID, PersonID: pHost.ID, SourceVersion: v1, Role: RoleUnknown, Status: StatusConfirmed, EvidenceKind: "user_confirmation"}).Error)
	require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: ep1.ID, PersonID: pGuest.ID, SourceVersion: v1, Role: RoleGuest, Status: StatusConfirmed, EvidenceKind: "user_confirmation"}).Error)
	require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: ep1.ID, PersonID: pExcluded.ID, SourceVersion: v1, Role: RoleGuest, Status: StatusConfirmed, EvidenceKind: "user_confirmation"}).Error)
	require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: ep1.ID, PersonID: pPending.ID, SourceVersion: v1, Role: RoleGuest, Status: StatusPending}).Error)

	for _, pid := range []uint{pHost.ID, pGuest.ID, pExcluded.ID} {
		id := pid
		require.NoError(t, db.Create(&models.PersonUserConfirmation{
			EpisodeID: ep1.ID, Kind: models.PersonConfirmationKindName, PersonID: &id,
			SourceVersion: v1, Status: StatusConfirmed,
		}).Error)
	}
	hostRole := RoleHost
	require.NoError(t, db.Create(&models.PersonAppearanceOverride{EpisodeID: ep1.ID, PersonID: pHost.ID, Role: &hostRole, Excluded: false, UpdatedAt: time.Now()}).Error)
	require.NoError(t, db.Create(&models.PersonAppearanceOverride{EpisodeID: ep1.ID, PersonID: pExcluded.ID, Excluded: true, UpdatedAt: time.Now()}).Error)

	// Speech attributions on ep1.
	gID := pGuest.ID
	hID := pHost.ID
	exID := pExcluded.ID
	frags := []models.SpeechAttribution{
		{EpisodeID: ep1.ID, PersonID: &hID, SourceKind: SourceTranscript, SourceVersion: v1, FragmentOrder: 1, SpeakerLabel: "S1", StartMS: 1000, Text: "欢迎李嘉宾来到现场。", Status: StatusConfirmed},
		{EpisodeID: ep1.ID, PersonID: &gID, SourceKind: SourceTranscript, SourceVersion: v1, FragmentOrder: 2, SpeakerLabel: "S2", StartMS: 5000, Text: "大家好，我是李嘉宾。", Status: StatusConfirmed},
		{EpisodeID: ep1.ID, PersonID: &gID, SourceKind: SourceTranscript, SourceVersion: v1, FragmentOrder: 3, SpeakerLabel: "S2", StartMS: 9000, Text: "这是第二段原话。", Status: StatusConfirmed},
		// Status confirmed in attribution table, but missing user confirmation -> must count as pending and NOT be reliable speech.
		{EpisodeID: ep1.ID, PersonID: &gID, SourceKind: SourceTranscript, SourceVersion: v1, FragmentOrder: 4, SpeakerLabel: "S2", StartMS: 12000, Text: "未核实片段。", Status: StatusConfirmed},
		// Excluded person's fragment -> must NOT be reliable speech.
		{EpisodeID: ep1.ID, PersonID: &exID, SourceKind: SourceTranscript, SourceVersion: v1, FragmentOrder: 5, SpeakerLabel: "S3", StartMS: 15000, Text: "已排除片段。", Status: StatusConfirmed},
	}
	for _, f := range frags {
		require.NoError(t, db.Create(&f).Error)
	}
	for _, f := range []models.SpeechAttribution{frags[0], frags[1], frags[2], frags[4]} {
		zero := uint(0)
		require.NoError(t, db.Create(&models.PersonUserConfirmation{
			EpisodeID: ep1.ID, Kind: models.PersonConfirmationKindAttribution, PersonID: &zero,
			SourceKind: f.SourceKind, SourceVersion: f.SourceVersion, FragmentOrder: f.FragmentOrder,
			SourceText: f.Text, SpeakerLabel: f.SpeakerLabel, AssignedPersonID: f.PersonID, Status: StatusConfirmed,
		}).Error)
	}

	// Episode 2: only old-version appearance -> must have 0 current confirmed people.
	require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: ep2.ID, PersonID: pGuest.ID, SourceVersion: v2Old, Role: RoleGuest, Status: StatusConfirmed}).Error)
	require.NoError(t, db.Create(&models.PersonUserConfirmation{EpisodeID: ep2.ID, Kind: models.PersonConfirmationKindName, PersonID: &gID, SourceVersion: v2Old, Status: StatusConfirmed}).Error)

	// Compare ListEpisodesPeopleSummary with ListEpisodePeople.
	summaries, err := svc.ListEpisodesPeopleSummary(ctx, []uint{ep1.ID, ep2.ID, ep1.ID, 99999})
	require.NoError(t, err)
	require.Len(t, summaries, 2)

	for _, epID := range []uint{ep1.ID, ep2.ID} {
		full, err := svc.ListEpisodePeople(ctx, epID)
		require.NoError(t, err)
		sum := summaries[epID]
		require.Equal(t, full.EpisodeID, sum.EpisodeID)
		require.Equal(t, full.SourceVersion, sum.SourceVersion)
		require.Equal(t, full.People, sum.People)
		require.Equal(t, full.ExcludedPeople, sum.ExcludedPeople)
	}
	require.Equal(t, v2, summaries[ep2.ID].SourceVersion)
	require.Empty(t, summaries[ep2.ID].People)

	// Compare optimized ReliableSpeech with CurrentFacts filtered by person.
	for _, pid := range []uint{pHost.ID, pGuest.ID, pExcluded.ID, pPending.ID} {
		got, err := svc.ReliableSpeech(ctx, ep1.ID, pid)
		require.NoError(t, err)
		allFacts, err := svc.CurrentFacts(ctx, ep1.ID)
		require.NoError(t, err)
		want := make([]AttributionFact, 0)
		for _, f := range allFacts {
			if f.Current && f.Status == StatusConfirmed && f.PersonID != nil && *f.PersonID == pid {
				want = append(want, f)
			}
		}
		require.Equal(t, want, got, "person %d", pid)
	}
	guestSpeech, err := svc.ReliableSpeech(ctx, ep1.ID, pGuest.ID)
	require.NoError(t, err)
	require.Len(t, guestSpeech, 2)
	excludedSpeech, err := svc.ReliableSpeech(ctx, ep1.ID, pExcluded.ID)
	require.NoError(t, err)
	require.Empty(t, excludedSpeech)

	// ConfirmedHitSpeakers: confirmed non-excluded fragment resolves speaker; unconfirmed/excluded returns 0.
	speakers, err := svc.ConfirmedHitSpeakers(ctx, []FragmentSpeakerQuery{
		{EpisodeID: ep1.ID, SourceVersion: v1, FragmentOrder: 1, Hit: "李嘉宾"},
	})
	require.NoError(t, err)
	require.Equal(t, pHost.ID, speakers[ep1.ID])

	unconfirmedSpeakers, err := svc.ConfirmedHitSpeakers(ctx, []FragmentSpeakerQuery{
		{EpisodeID: ep1.ID, SourceVersion: v1, FragmentOrder: 4, Hit: "未核实"},
	})
	require.NoError(t, err)
	require.Zero(t, unconfirmedSpeakers[ep1.ID])

	excludedSpeakers, err := svc.ConfirmedHitSpeakers(ctx, []FragmentSpeakerQuery{
		{EpisodeID: ep1.ID, SourceVersion: v1, FragmentOrder: 5, Hit: "已排除"},
	})
	require.NoError(t, err)
	require.Zero(t, excludedSpeakers[ep1.ID])
}
