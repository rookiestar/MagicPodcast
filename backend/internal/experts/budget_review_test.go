package experts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
)

func TestSharedLastSlot(t *testing.T) {
	for _, priority := range []string{"simultaneous", "identity", "tracking", "extraction"} {
		t.Run(priority, func(t *testing.T) { competeForSlot(t, priority) })
	}
}

func competeForSlot(t *testing.T, priority string) {
	t.Setenv("MAGIC_EXPERT_TRACKING_LIMIT", "3")
	ctx := t.Context()
	env, id := setupTracking(t, 4)
	s := env.svc
	reader := &trackingLiveFixture{fakePeople: env.people, t: t}
	s.people = TrackingPeople(env.db, reader)
	view := env.people.episodes[2]
	view.Draft = nil
	view.Attributions = nil
	env.people.episodes[2] = view
	extractor := &scriptedExtractor{outputs: []ExtractOutput{{}}}
	s.WithStatementExtractor(extractor)
	candidate := confirmedGuest(t, env, 3, 8)
	view3 := env.people.episodes[3]
	view3.Draft = nil
	env.people.episodes[3] = view3
	ref := confirmedGuest(t, env, 4, 11)
	pair := env.reviewed(t, ref, candidate)
	candidate = pair[1]
	// 三个独立请求共享同一数据库，隔离各自的模拟人物读取计数。
	trackingBase := *env.people
	trackingReader := &trackingLiveFixture{fakePeople: &trackingBase, t: t}
	tracker := TrackingPeople(env.db, trackingReader).(*trackedPeople)
	seedBase := *env.people
	seedReader := &trackingLiveFixture{fakePeople: &seedBase, t: t}
	manual := *s
	manual.people = TrackingPeople(env.db, seedReader)
	for _, key := range []string{"one", "two"} {
		state, _, err := s.reserveSeedCheck(ctx, key)
		require.NoError(t, err)
		require.Equal(t, "reserved", state)
	}
	profile, err := s.people.(*trackedPeople).profile(ctx, id)
	require.NoError(t, err)
	episodes, err := trackingEpisodes(env.db, 2)
	require.NoError(t, err)
	ep := episodes[0]
	row := models.ExpertTracking{ExpertID: id, EpisodeID: 2, Profile: trackingDigest(profile), Snapshot: trackingDigest(ep)}
	start := make(chan struct{})
	errs := make(chan error, 3)
	seed := make(chan string, 1)
	tasks := map[string]func() error{
		"identity": func() error {
			out, err := manual.CheckSeed(ctx, IdentityRequest{Reference: pair[0], Candidate: candidate})
			seed <- out.Status
			return err
		},
		"tracking":   func() error { return s.checkTracking(ctx, tracker, profile, ep, &row) },
		"extraction": func() error { return s.extractNext(ctx, id) },
	}
	if first := tasks[priority]; first != nil {
		require.NoError(t, first())
		delete(tasks, priority)
	}
	for _, task := range tasks {
		go func() { <-start; errs <- task() }()
	}
	close(start)
	for range tasks {
		assert.NoError(t, <-errs)
	}
	require.False(t, t.Failed())
	total := trackingReader.calls + seedReader.calls + extractor.calls
	state := <-seed
	t.Logf("建档核验 %d 次，后台识别 %d 次，观点整理 %d 次", seedReader.calls, trackingReader.calls, extractor.calls)
	require.Equal(t, 1, total)
	if seedReader.calls == 0 {
		require.Equal(t, trackWaiting, state)
	}
	switch priority {
	case "identity":
		require.Equal(t, 1, seedReader.calls)
	case "tracking":
		require.Equal(t, 1, trackingReader.calls)
	case "extraction":
		require.Equal(t, 1, extractor.calls)
	}
	left, err := s.trackingBalance(ctx)
	require.NoError(t, err)
	require.Zero(t, left)
	now := time.Now()
	s.WithNow(func() time.Time { return now.Add(25 * time.Hour) })
	left, err = s.trackingAllowance(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, left)
}
