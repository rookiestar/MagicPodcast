package stance

import "testing"

func TestAttributionIncludesSpeakerContext(t *testing.T) {
	for _, tc := range []struct {
		name, said, quote, claim string
		want                     bool
	}{
		{"否定", "我不支持所有体验课收费。", "支持所有体验课收费", "我支持所有体验课收费", false},
		{"双重否定", "我并非不支持开放复核。", "不支持开放复核", "我不支持开放复核", false},
		{"假设", "如果门店连续盈利，我会支持增加门店。", "我会支持增加门店", "我会支持增加门店", false},
		{"反问", "难道我支持把所有人都辞掉吗？", "我支持把所有人都辞掉", "我支持把所有人都辞掉", false},
		{"转述", "小陈认为应该追加预算，我没有这个主张。", "应该追加预算", "我认为应该追加预算", false},
		{"整句中的归属", "小陈认为应该追加预算，我没有这个主张。", "小陈认为应该追加预算", "我认为应该追加预算", false},
		{"对话中的他人", "我听小郭说应该追加预算，我没有这个主张。", "应该追加预算", "我认为应该追加预算", false},
		{"引用中自称", "她说：“我主张提前签约”，我保留意见。", "我主张提前签约", "我主张提前签约", false},
		{"原话中的后半句", "小陈认为应该追加预算，但我认为应该先复核。", "我认为应该先复核", "我认为应该先复核", true},
		{"确实是本人观点", "我认为应该先复核。", "应该先复核", "我认为应该先复核", true},
		{"时间变化", "以前我支持全面改版，现在我支持逐步试点。", "我支持全面改版", "我支持全面改版", false},
		{"准确原话", "我支持逐步试点。", "我支持逐步试点。", "我支持逐步试点。", true},
		{"并列原话", "我不支持全面改版，但我支持逐步试点。", "我不支持全面改版，但我支持逐步试点。", "我不支持全面改版，但我支持逐步试点。", true},
		{"条件原话", "只有按期对账，才能准时结算。", "只有按期对账，才能准时结算。", "只有按期对账，才能准时结算。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AttributedClaim(tc.said, tc.quote, tc.claim); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestStreamingClaimsKeepTheirSpeaker(t *testing.T) {
	cases := []struct {
		speech, claim string
		want          bool
	}{
		{"小陈认为应该追加预算，我没有这个主张。", "我认为应该追加预算。", false},
		{"小陈认为应该追加预算，我没有这个主张。", "我认为应该追加预算，明年执行。", false},
		{"小陈认为应该追加预算，我没有这个主张。", "应该追加预算。", false},
		{"小陈认为应该追加预算，我没有这个主张。", "小陈认为应该追加预算。", true},
		{"小陈认为需要加人，但我认为应该缩减规模。", "他认为应该缩减规模。", true},
		{"我认为应该先复核。", "他认为应该先复核。", true},
	}
	for _, c := range cases {
		if got := SentenceSupported(c.speech, c.claim); got != c.want {
			t.Errorf("%q => %q got %v want %v", c.speech, c.claim, got, c.want)
		}
	}
}
