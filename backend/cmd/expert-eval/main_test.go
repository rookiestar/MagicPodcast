package main

import "testing"

func TestReplayRequiresEveryCurrentFragmentAndConfirmedPerson(t *testing.T) {
	id, other := uint(7), uint(9)
	attrs := attributionsByEpisode([]attributionRow{
		{EpisodeID: 1, SourceVersion: "v1", PersonID: &id, FragmentOrder: 1, Status: "confirmed"},
		{EpisodeID: 1, SourceVersion: "v2", PersonID: &id, FragmentOrder: 2, Status: "confirmed"},
		{EpisodeID: 1, SourceVersion: "v2", PersonID: &other, FragmentOrder: 3, Status: "confirmed"},
	}, 1, "v2")
	for _, tc := range []struct {
		name                string
		orders              []int
		confirmed, excluded bool
		want                string
	}{
		{"valid", []int{2}, true, false, verdictCorrect},
		{"mixed", []int{2, 3}, true, false, verdictWrong},
		{"excluded", []int{2}, true, true, verdictWrong},
		{"stale", []int{1, 2}, true, false, verdictUnmatched},
		{"empty", nil, true, false, verdictUnmatched},
		{"no name confirmation", []int{2}, false, false, verdictUnmatched},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyAdoption(draftMatch{PersonID: id, Orders: tc.orders}, appearanceView{confirmed: map[uint]bool{id: tc.confirmed}, excluded: map[uint]bool{id: tc.excluded}}, attrs)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
