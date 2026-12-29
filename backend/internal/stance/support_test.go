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

func TestFullCitationDoesNotAuthorizeDroppingContext(t *testing.T) {
	for _, tc := range []struct{ speech, wrong, right string }{
		{"如果盈利，我才支持扩张。", "他才支持扩张。", "如果盈利，他才支持扩张。"},
		{"2024年我支持扩张，现在我反对。", "他现在支持扩张。", "2024年我支持扩张，现在我反对。"},
		{"小陈支持扩张，我没表态。", "他支持扩张。", "小陈支持扩张，我没表态。"},
		{"主持人问我是否赞成扩张，我没考虑。", "他赞成扩张。", "主持人问我是否赞成扩张，我没考虑。"},
		{"如果投票通过才支持扩大生产。", "他才支持扩大生产。", "如果投票通过才支持扩大生产。"},
		{"只有全体同意，我才支持增加预算。", "他才支持增加预算。", "只有全体同意，他才支持增加预算。"},
		{"如果成本减半，我就支持新工厂扩产。", "如果成本翻倍，他就支持新工厂扩产。", "如果成本减半，他就支持新工厂扩产。"},
		{"小李支持减少试用期，我没有表态。", "他支持减少试用期。", "小李支持减少试用期，我没有表态。"},
		{"2023年我支持缩短交付时间，今天我反对。", "他现在支持缩短交付时间。", "2023年我支持缩短交付时间，今天我反对。"},
		{"主持人问我是否支持提前开业，我还没想好。", "他支持提前开业。", "主持人问我是否支持提前开业，我还没想好。"},
		{"假如预算翻倍，我才赞成建设新工厂。", "他赞成建设新工厂。", "假如预算翻倍，他才赞成建设新工厂。"},
		{"难道我们应该立即撤销质量检查吗？", "他认为应该立即撤销质量检查。", "他反问难道我们应该立即撤销质量检查吗？"},
		{"同事说我支持立刻扩张，其实我的观点相反。", "他支持立刻扩张。", "同事说我支持立刻扩张，其实我的观点相反。"},
		{"过去我支持直接扩大招生名额，现在我反对。", "他现在支持直接扩大招生名额。", "过去我支持直接扩大招生名额，现在我反对。"},
		{"我以前不支持开展小批量试验，现在支持。", "他现在不支持开展小批量试验。", "我以前不支持开展小批量试验，现在支持。"},
		{"对方主张无限增加采购额度，我只支持分期付款。", "他主张无限增加采购额度。", "我只支持分期付款。"},
	} {
		t.Run(tc.speech, func(t *testing.T) {
			if AttributedClaim(tc.speech, tc.speech, tc.wrong) || SentenceSupported(tc.speech, tc.wrong) {
				t.Errorf("accepted %s", tc.wrong)
			}
			if !AttributedClaim(tc.speech, tc.speech, tc.right) {
				t.Errorf("rejected statement %s", tc.right)
			}
			if !SentenceSupported(tc.speech, tc.right) {
				t.Errorf("rejected answer %s", tc.right)
			}
		})
	}
}

func TestPastPositionCannotBecomeCurrentAdvice(t *testing.T) {
	for _, past := range []string{"此前", "之前", "先前", "曾经"} {
		t.Run(past, func(t *testing.T) {
			earlier := past + "我反对临时搬迁"
			source := earlier + "，现在我支持临时搬迁。"
			if !SentenceSupported(source, earlier) || !SentenceSupported(source, "现在我支持临时搬迁") {
				t.Fatal("both original, time-qualified positions must remain readable")
			}
			for _, claim := range []string{"他现在反对临时搬迁", "他反对临时搬迁"} {
				if SentenceSupported(source, claim) || QuoteSupported(source, "反对临时搬迁", claim) {
					t.Errorf("attributed an earlier position to the present: %q", claim)
				}
			}
		})
	}
}

func TestMixedContextAttribution(t *testing.T) {
	for _, x := range []struct {
		name, words, result string
		allowed             bool
	}{
		{"先反对后转述", "我不支持改为隔周送报，邻居支持改为隔周送报。", "我支持改为隔周送报。", false},
		{"延续的是他人的决定", "过去我不赞成放开预约名额，现在同事赞成了。", "他现在赞成放开预约名额。", false},
		{"相邻反问不能补立场", "过去我支持取消单场限额，现在不支持了？", "如今我不支持取消单场限额。", false},
		{"前提仍在后半句", "我不同意关停夜间阅览室，只有提出替代地点我现在才同意。", "我现在同意关停夜间阅览室。", false},
		{"另一场改口", "去年我同意开设通宵阅览室，后来换了会议主题，现在不同意了。", "他现在不同意开设通宵阅览室。", false},
		{"明确第三人称改写", "当初我赞成开设短训班，现在我不赞成了。", "他现在不赞成开设短训班。", true},
		{"保留完整转述归属", "邻居支持改为隔周送报，我不支持改为隔周送报。", "邻居支持改为隔周送报。", true},
		{"现场提问后本人否认", "我在读现场提问：“您同意减少周四的接驳吗？”我不同意减少周四的接驳。", "我同意减少周四的接驳。", false},
		{"引语前的提问", "你支持压缩午休时间吗？我不支持压缩午休时间。", "我支持压缩午休时间。", false},
		{"别人的意见", "小何支持夜间施工。我不支持夜间施工。", "我支持夜间施工。", false},
		{"对方带条件", "只有提前通知，我才支持延长试运行。我不支持延长试运行。", "我支持延长试运行。", false},
		{"替换议题", "我不支持拆除操场的看台。我支持更新跑道的地胶。", "我支持拆除操场的看台。", false},
		{"换主题与时态", "早先我支持拆除操场的看台，现在我支持增加储物柜。", "我现在支持拆除操场的看台。", false},
		{"词相同但判断不同", "我认为不该拆除操场的看台。我认为需要增加饮水机。", "我认为应该拆除操场的看台。", false},
		{"反方向", "我支持周末开放阅览室，但我不支持周末打开档案室。", "我不支持周末开放阅览室。", false},
		{"提问后保留本人原话", "你支持压缩午休时间吗？我不支持压缩午休时间。", "我不支持压缩午休时间。", true},
		{"不同主张都应可引用", "我不支持拆除操场的看台。我支持更新跑道的地胶。", "他支持更新跑道的地胶。", true},
		{"前提未删", "只有提前通知，我才支持延长试运行。我不支持延长试运行。", "只有提前通知，我才支持延长试运行。", true},
		{"时间变化省略同一对象", "上个月我不支持延长自习时间，现在我支持。", "他现在支持延长自习时间。", true},
		{"现在改为否定", "三年前我支持取消周末自习，现在不支持了。", "他现在不支持取消周末自习。", true},
		{"同一人前后明确改口", "我不支持增开夜市，但后来我支持增开夜市。", "我支持增开夜市。", true},
	} {
		t.Run(x.name, func(t *testing.T) {
			if got := SentenceSupported(x.words, x.result); got != x.allowed {
				t.Errorf("shown %v want %v", got, x.allowed)
			}
		})
	}
}
