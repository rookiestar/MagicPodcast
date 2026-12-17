package personidentity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRoleEvidenceMatchesParticipant(t *testing.T) {
	for _, tc := range []struct{ notes, role, quote, want string }{
		{"本期主播林言，嘉宾王清。", RoleUnknown, "", RoleHost},
		{"本期主播林言，嘉宾王清。", RoleGuest, "嘉宾王清", RoleHost},
		{"林言出席，嘉宾王清。", RoleGuest, "嘉宾王清", RoleUnknown},
		{"林言出席，本期嘉宾是一位匿名工程师。", RoleHost, "本期嘉宾是一位匿名工程师", RoleUnknown},
		{"林言出席，他不是主持人。", RoleHost, "他不是主持人", RoleUnknown},
		{"主播林言，嘉宾林言。", RoleHost, "主播林言", RoleUnknown},
		{"主播林言明，林言出席。", RoleUnknown, "", RoleUnknown},
		{"上期主播林言，本期林言出席。", RoleUnknown, "", RoleUnknown},
		{"本期嘉宾：林言（作家）。", RoleUnknown, "", RoleGuest},
		{"主播林言。更正：林言不是主播。", RoleHost, "主播林言", RoleUnknown},
		{"林言出席，嘉宾王清。", RoleGuest, "林言出席，嘉宾王清", RoleUnknown},
		{"林言出席，嘉宾王清。", RoleGuest, "嘉宾", RoleUnknown},
		{"本期主播林言，嘉宾王清。", RoleHost, "主播林言", RoleHost},
		{"主播王清邀请林言。", RoleHost, "主播王清邀请林言", RoleUnknown},
		{"主播王清邀请林言。", RoleGuest, "主播王清邀请林言", RoleGuest},
		{"本期由林言担任主持人。", RoleHost, "本期由林言担任主持人", RoleHost},
		{"本期嘉宾林言明，林言出席。", RoleGuest, "本期嘉宾林言明", RoleUnknown},
		{"上期主播林言，本期林言出席。", RoleHost, "主播林言", RoleUnknown},
		{"本期没有邀请林言。", RoleGuest, "本期没有邀请林言", RoleUnknown},
		{"林言出席。", RoleUnknown, "", RoleUnknown},
	} {
		t.Run(tc.notes+tc.role, func(t *testing.T) {
			e := identityEvidence{Source: SourceShowNotes, Quote: "林言"}
			p := identityProposal{
				Name: "林言", NameEvidence: e, PresenceEvidence: e,
				Kind: "participant", PresenceBasis: "introduced_participant", Status: StatusConfirmed,
				Role: tc.role, RoleEvidence: identityEvidence{Source: SourceShowNotes, Quote: tc.quote},
			}
			raw, err := json.Marshal(map[string]any{"people": []identityProposal{p}})
			require.NoError(t, err)
			got, err := decodeIdentitySuggestions(raw, EpisodeSources{ShowNotes: tc.notes})
			require.NoError(t, err)
			require.Len(t, got, 1)
			require.Equal(t, tc.want, got[0].Role)
			var proof identityProposal
			require.NoError(t, json.Unmarshal([]byte(got[0].EvidenceLocator), &proof))
			if tc.want == RoleUnknown {
				require.Empty(t, proof.RoleEvidence.Quote)
			} else {
				require.Contains(t, proof.RoleEvidence.Quote, "林言")
				require.Contains(t, tc.notes, proof.RoleEvidence.Quote)
			}
		})
	}
}

func TestRoleConflictWithTranscript(t *testing.T) {
	p := identityProposal{Name: "林言", Status: StatusConfirmed, Role: RoleGuest, RoleEvidence: identityEvidence{Source: SourceTranscript, Quote: "我是嘉宾林言"}}
	verifyRole(&p, "本期主播林言。")
	require.Equal(t, RoleUnknown, p.Role)
	require.Empty(t, p.RoleEvidence)
}
