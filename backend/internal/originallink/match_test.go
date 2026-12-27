package originallink

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func sampleEpisode(n int) (Target, Candidate, Candidate) {
	id := fmt.Sprintf("%024x", n)
	ep := Target{ID: uint(n), Title: fmt.Sprintf("第%d期  Ａ!", n), Input: Input{GUID: fmt.Sprintf("guid-%d", n)}, Audio: fmt.Sprintf("https://tk.wavpub.com/%d.m4a?key=1", n), Published: time.Date(2026, 12, 26, 7, 23, 1, 0, time.UTC), Duration: 6040}
	xyz := Candidate{ShowID: "6252b281d32de5100e54352d", EpisodeID: id, Title: fmt.Sprintf("第%d期 A!", n), Audio: ep.Audio, Duration: ep.Duration, Published: ep.Published.In(time.FixedZone("UTC+8", 28800)).Add(time.Millisecond), URL: "https://www.xiaoyuzhoufm.com/episode/" + id}
	apple := Candidate{ShowID: "1612014744", EpisodeID: fmt.Sprint(n), GUID: ep.Input.GUID, Title: ep.Title, Audio: "https://other.test/audio", Published: ep.Published, URL: fmt.Sprintf("https://podcasts.apple.com/cn/podcast/id1612014744?i=%d", n)}
	return ep, xyz, apple
}

func TestMatchBatchPriority(t *testing.T) {
	var targets []Target
	x, a := Candidates{ShowID: "6252b281d32de5100e54352d"}, Candidates{ShowID: "1612014744"}
	// Fixed public directory snapshot for 后互联网时代的乱弹, 2026-12-27.
	rows := []struct {
		n                        uint
		title, audio, guid       string
		published                int64
		duration                 int
		existing, xyzID, appleID string
	}{
		{245, "第245期 人类公敌", "https://tk.wavpub.com/WPTK_xgr5peE7EavUArUw.m4a", "3f822a5f-c88d-4cab-9fd7-a6e377c02058", 1798269781, 6040, "", "", "1000809469237"},
		{244, "第244期 预防瘫坐在地", "https://tk.wavpub.com/WPTK_WMdxWlseEmRecXpD.m4a", "64734bb8-e57a-4ab0-a96a-e896e6aa5f1e", 1797614856, 7700, "", "6b256f11f0445a2001b3ff8d", "1000808253767"},
		{243, "第243期 帝国生存指南", "https://tk.wavpub.com/WPTK_to75gBu8Zi9ifbRM.m4a", "26a9bae4-2bea-4e40-9d33-a3865f8d4857", 1797059506, 7226, "", "6b1cf6a13138cd2cca99671d", "1000807099350"},
		{242, "第242期 当 GTA 不再是 GTA", "https://tk.wavpub.com/WPTK_EjSZ0RCBwQMHPkQw.m4a", "eb58ea52-d21f-49d7-9a29-b84b3a85ec60", 1796455107, 6003, "", "6b13bbe4c791fae855f38a06", "1000805833830"},
		{241, "第241期 猜想的黎曼", "https://tk.wavpub.com/WPTK_Hv2naE0H6lekvywV.m4a", "126ceb6e-245f-4f74-872b-44fff1b48b9e", 1795966349, 5945, "", "6b0c494248d4d535e6d9889d", "1000804687940"},
		{240, "第240期 深圳时刻", "https://tk.wavpub.com/WPTK_Wb0BQtmS3aR36fxs.mp3", "6763876f-0d3b-4f23-bc53-14048384f96c", 1795182439, 7690, "", "", "1000803130863"},
		{239, "第239期 帝国的绞杀", "https://tk.wavpub.com/WPTK_ROOh3UZTKKWl4ca7.mp3", "674bc8f3-40f6-4f53-87bb-81730a1f1400", 1794586271, 5580, "", "6af739eb3259e0f6e2d5c8cd", "1000801759000"},
		{238, "第238期 帝国新纪元", "https://tk.wavpub.com/WPTK_0g79h9C9lB3OE7o0.mp3", "87607222-d55a-41de-aa79-866f23640d5a", 1793985774, 6107, "", "6aee0d0130b2f21e466b47f8", "1000800281289"},
		{237, "第237期 老欧洲现形记", "https://tk.wavpub.com/WPTK_s97ZvErRWm0Qqzg3.mp3", "40e2a02b-632d-4ecd-9bed-c57a80a40f92", 1793379539, 6203, "", "6ae4cce3e9f449d465128301", "1000798930518"},
		{236, "第236期 不一样的黑客松", "https://tk.wavpub.com/WPTK_C33WWqGuLqHQNYJV.mp3", "ec0f50fb-2db8-4487-9ed2-e23c71c03807", 1792916036, 8029, "", "6addbdd76414e2bb75d86d4b", "1000797996891"},
		{235, "第235期 中国巴西大对账", "https://tk.wavpub.com/WPTK_wsFo5bbQuetrNrsS.mp3", "https://hosting.wavpub.cn/pie/?p=841", 1792218028, 5826, "https://hosting.wavpub.cn/pie/?p=841", "6ad316a8336a696d211fc9ab", "1000796774157"},
	}
	for _, r := range rows {
		ep := Target{ID: r.n, Title: r.title, Audio: r.audio, Published: time.Unix(r.published, 0), Duration: r.duration, Input: Input{GUID: r.guid, ExistingLink: r.existing}}
		if r.xyzID != "" {
			x.Items = append(x.Items, Candidate{ShowID: x.ShowID, EpisodeID: r.xyzID, Title: r.title, Audio: r.audio, Published: ep.Published, Duration: r.duration, URL: "https://www.xiaoyuzhoufm.com/episode/" + r.xyzID})
		}
		a.Items = append(a.Items, Candidate{ShowID: a.ShowID, EpisodeID: r.appleID, GUID: r.guid, Title: r.title, Published: ep.Published, URL: "https://podcasts.apple.com/cn/podcast/id1612014744?i=" + r.appleID})
		targets = append(targets, ep)
	}
	calls := 0
	lookup := func(_ context.Context, s Source, pending []Target) Candidates {
		calls++
		expect := map[Source]int{SourceOfficial: 10, SourceXiaoyuzhou: 10, SourceApple: 2}
		if len(pending) != expect[s] {
			t.Fatalf("%s pending=%d", s, len(pending))
		}
		return map[Source]Candidates{SourceXiaoyuzhou: x, SourceApple: a}[s]
	}
	decisions := MatchBatch(context.Background(), targets, lookup)
	for i, ep := range targets {
		d := decisions[ep.ID]
		want := SourceXiaoyuzhou
		switch ep.ID {
		case 235:
			want = SourceExisting
		case 240, 245:
			want = SourceApple
		}
		if d.Source != want || d.Reason == "" {
			t.Fatalf("%d: %v", ep.ID, d)
		}
		t.Log(ep.ID, d)
		if want != SourceExisting {
			targets[i].Input.ExistingLink = d.URL
		}
	}
	if calls != 3 {
		t.Fatal(calls)
	}
	calls = 0
	for _, d := range MatchBatch(context.Background(), targets, lookup) {
		if d.Source != SourceExisting || d.URL != "" {
			t.Fatal(d)
		}
	}
	if calls != 0 {
		t.Fatal(calls)
	}
}

func TestMatchMissingEvidenceAndConflict(t *testing.T) {
	ep, x, a := sampleEpisode(245)
	run := func(t *testing.T, xyz, apple Candidates, want Source) {
		t.Helper()
		d := MatchBatch(context.Background(), []Target{ep}, func(_ context.Context, s Source, _ []Target) Candidates {
			if s == SourceApple && want == SourceConflict && len(xyz.Items) > 0 {
				t.Fatal("conflict passed to Apple")
			}
			return map[Source]Candidates{SourceXiaoyuzhou: xyz, SourceApple: apple}[s]
		})[ep.ID]
		if d.Source != want || d.Reason == "" || (want == SourceConflict || want == SourceNone || want == SourceFailed) && d.URL != "" {
			t.Fatalf("want %s got %v", want, d)
		}
	}
	apple := Candidates{ShowID: a.ShowID, Items: []Candidate{a}}
	run(t, Candidates{Err: context.DeadlineExceeded}, apple, SourceApple)
	run(t, Candidates{Err: context.DeadlineExceeded}, Candidates{}, SourceFailed)
	run(t, Candidates{}, Candidates{}, SourceNone)
	for _, change := range []func(*Candidate){
		func(c *Candidate) { c.Audio += "2" },
		func(c *Candidate) { c.Duration++ },
		func(c *Candidate) { c.Title = "第245期 A" },
		func(c *Candidate) { c.Title = "第246期 A!" },
		func(c *Candidate) { c.Published = c.Published.Add(time.Second) },
	} {
		bad := x
		change(&bad)
		run(t, Candidates{ShowID: x.ShowID, Items: []Candidate{bad}}, apple, SourceApple)
	}
	other := x
	other.ShowID = "another-show"
	run(t, Candidates{ShowID: x.ShowID, Items: []Candidate{other}}, apple, SourceConflict)
	run(t, Candidates{ShowID: x.ShowID, Items: []Candidate{x, x}}, apple, SourceConflict)
	for _, link := range []string{"https://podcasts.apple.com/cn/podcast/id1612014744?i=244", "https://podcasts.apple.com/cn/podcast/id1612014745?i=245", a.URL + "&i=111"} {
		bad := a
		bad.URL = link
		run(t, Candidates{}, Candidates{ShowID: a.ShowID, Items: []Candidate{bad}}, SourceConflict)
	}
	bad := a
	bad.Title += "?"
	run(t, Candidates{}, Candidates{ShowID: a.ShowID, Items: []Candidate{bad}}, SourceNone)
}

func TestMatchSharedAndExisting(t *testing.T) {
	ep, _, _ := sampleEpisode(245)
	other := ep
	other.ID++
	lookup := func(context.Context, Source, []Target) Candidates { t.Fatal("unexpected query"); return Candidates{} }
	ep.Input.ExistingLink = "javascript:alert(1)"
	ep.Input.RSSLink = "https://example.org/new"
	if d := MatchBatch(context.Background(), []Target{ep}, lookup)[ep.ID]; d.Source != SourceExisting || d.URL != "" {
		t.Fatal(d)
	}
	if d := Resolve(ep.Input); d.URL != ep.Input.RSSLink {
		t.Fatal(d)
	}
	ep.Input.ExistingLink = " "
	other.Input.RSSLink = ep.Input.RSSLink
	for _, d := range MatchBatch(context.Background(), []Target{ep, other}, lookup) {
		if d.Source != SourceConflict || d.URL != "" {
			t.Fatal(d)
		}
	}
	other.Input.ExistingLink = ep.Input.RSSLink
	out := MatchBatch(context.Background(), []Target{ep, other}, lookup)
	if out[ep.ID].Source != SourceConflict || out[other.ID].Source != SourceExisting {
		t.Fatal(out)
	}
}

func TestMatchVerifiedPublisherAndBatchConflict(t *testing.T) {
	ep, _, _ := sampleEpisode(245)
	other := ep
	other.ID++
	lookup := func(_ context.Context, s Source, rows []Target) Candidates {
		if s != SourceOfficial {
			t.Fatal("unexpected lower priority lookup")
		}
		byID := make(map[uint]Decision)
		for _, r := range rows {
			byID[r.ID] = Decision{URL: "https://hosting.wavpub.cn/pie/ep235/", Source: s, Reason: "已核实单集页"}
		}
		return Candidates{ByID: byID}
	}
	if d := MatchBatch(context.Background(), []Target{ep}, lookup)[ep.ID]; d.Source != SourceOfficial || d.URL == "" {
		t.Fatal(d)
	}
	for _, d := range MatchBatch(context.Background(), []Target{ep, other}, lookup) {
		if d.Source != SourceConflict || d.URL != "" {
			t.Fatal(d)
		}
	}
}

func TestMatchAppleRequiresEvidence(t *testing.T) {
	ep, _, a := sampleEpisode(245)
	for _, change := range []func(*Candidate){
		func(c *Candidate) { c.GUID = "" },
		func(c *Candidate) { c.GUID += "changed" },
		func(c *Candidate) { c.Published = time.Time{} },
		func(c *Candidate) { c.Title = "" },
	} {
		bad := a
		change(&bad)
		if candidateIdentity(ep, bad, SourceApple) {
			t.Fatal("insufficient evidence", bad)
		}
	}
}

func TestConflictingCrossShowRecords(t *testing.T) {
	_, xyz, apple := sampleEpisode(245)
	rows := []Record{
		{PodcastID: 1, EpisodeID: 1, Decision: Decision{URL: xyz.URL}},
		{PodcastID: 2, EpisodeID: 2, Decision: Decision{URL: xyz.URL + "?from=other"}},
		{PodcastID: 1, EpisodeID: 3, Decision: Decision{URL: apple.URL}},
		{PodcastID: 2, EpisodeID: 4, Decision: Decision{URL: "https://podcasts.apple.com/podcast/id333?i=245"}},
	}
	RejectSharedRecords(rows)
	for _, r := range rows {
		if r.Source != SourceConflict || r.URL != "" {
			t.Fatal(r)
		}
	}
}
