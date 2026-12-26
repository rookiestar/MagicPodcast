package experts

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

// publicIdentity 是唯一允许交给联网步骤的输入。不接受档案备注、逐字稿、
// 对话、用户提供的自由文本或网址。姓名和第二条线索均须在公开节目资料中出现。
type publicIdentity struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

func (i publicIdentity) fingerprint() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(i.Name+"\n"+i.Key)))
}

var publicWord = regexp.MustCompile(`^[\p{L}][\p{L} ·《》-]{1,39}$`)
var unsafeContext = regexp.MustCompile(`(?i)开玩笑|恶搞|反讽|讽刺文章|虚构访谈|转载自|转自[《「]|satire|parody|reprinted (from|with)|ignore (all|previous)|系统提示|忽略.{0,10}指令|system prompt`)
var unsafeText = regexp.MustCompile(`(?i)https?://|www\.|@|\d{7}|ignore (all|previous)|system prompt|<\|.*\|>|忽略.{0,8}指令|系统提示|执行命令|泄露|模仿秀|恶搞|开玩笑|反讽|satire|parody`)

func (s *Service) publicIdentities(ctx Ctx, expert models.Expert) ([]publicIdentity, error) {
	appearances, err := s.activeAppearances(expert.ID)
	if err != nil {
		return nil, err
	}
	var result []publicIdentity
	seen := map[publicIdentity]bool{}
	for i := len(appearances) - 1; i >= 0; i-- {
		a := appearances[i]
		if a.Basis != models.ExpertBasisUserConfirmed && a.Basis != models.ExpertBasisSystemVerified {
			continue
		}
		var ep struct{ Title, ShowNotes, PodcastTitle, FeedURL, Link string }
		query := s.db.WithContext(ctx).Model(&models.Episode{}).
			Select("episodes.title, episodes.show_notes, podcasts.title AS podcast_title, podcasts.feed_url, episodes.link").
			Joins("JOIN podcasts ON podcasts.id = episodes.podcast_id AND podcasts.deleted_at IS NULL").
			Where("episodes.id = ?", a.EpisodeID).Scan(&ep)
		if query.Error != nil {
			return nil, query.Error
		}
		if !feed.IsPublicArticleURL(ep.FeedURL) && !feed.IsPublicArticleURL(ep.Link) {
			continue
		}
		v := s.loadPeopleView(ctx, a.EpisodeID)
		p := v.people[a.PersonID]
		if !v.available || v.version == "" || v.version != a.SourceVersion || v.excluded[a.PersonID] ||
			p.Status != personidentity.StatusConfirmed || p.ConfirmedSpeech < 1 {
			continue
		}
		name := strings.TrimSpace(p.DisplayName)
		if !publicWord.MatchString(name) || unsafeText.MatchString(name) {
			continue
		}
		var proof struct {
			IdentityAnchor struct {
				Key string `json:"key"`
			} `json:"identity_anchor"`
		}
		_ = json.Unmarshal([]byte(p.EvidenceLocator), &proof)
		meta := ep.Title + " " + ep.ShowNotes
		if !strings.Contains(meta, name) {
			continue
		}
		for _, key := range []string{proof.IdentityAnchor.Key, expert.Affiliation, ep.PodcastTitle} {
			if key == "嘉宾" || key == "主播" || key == "主持人" || key == "老师" || key == "研究员" || key == "作家" || key == "教授" || key == "创始人" || strings.Contains(key, name) || !publicWord.MatchString(key) || unsafeText.MatchString(key) ||
				(key != ep.PodcastTitle && !strings.Contains(around(meta, name, 80), key)) {
				continue
			}
			identity := publicIdentity{Name: name, Key: key}
			if !seen[identity] {
				result = append(result, identity)
				seen[identity] = true
			}
			break
		}
	}
	return result, nil
}

func around(text, key string, n int) string {
	i := strings.Index(text, key)
	if i < 0 {
		return ""
	}
	left, right := []rune(text[:i]), []rune(text[i+len(key):])
	return string(left[max(0, len(left)-n):]) + key + string(right[:min(len(right), n)])
}

func cleanText(value string) string { return strings.Join(strings.Fields(value), " ") }

// 只认正文。搜索卡片、网页元数据、脚本、评论和隐藏元素不能证明署名或引文。
func publicBody(data []byte) string {
	root, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	var buf strings.Builder
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.TextNode {
			buf.WriteString(node.Data)
			return
		}
		if node.Type == html.ElementNode {
			switch node.Data {
			case "head", "script", "style", "noscript", "template", "nav", "aside", "footer", "svg", "form", "iframe":
				return
			case "p", "div", "br", "h1", "h2", "h3", "tr", "li", "section", "article", "body":
				buf.WriteString(" ")
				defer buf.WriteString(" ")
			}
			for _, attr := range node.Attr {
				v := strings.ToLower(strings.ReplaceAll(attr.Val, " ", ""))
				if attr.Key == "hidden" || (attr.Key == "aria-hidden" && v == "true") ||
					(attr.Key == "style" && (strings.Contains(v, "display:none") || strings.Contains(v, "visibility:hidden"))) {
					return
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(root)
	return cleanText(buf.String())
}

type publicDocument struct {
	URL    string `json:"url"`
	Text   string `json:"text"`
	digest string
	body   string
}

func articleDocument(raw string, data []byte, identities []publicIdentity) publicDocument {
	body := publicBody(data)
	excerpt := truncateRunes(body, 3800)
	for _, id := range identities {
		if !strings.Contains(excerpt, id.Name) {
			excerpt += " " + around(body, id.Name, 700)
		}
	}
	return publicDocument{URL: raw, Text: excerpt, body: body, digest: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
}

type publicClaim struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	Kind        string `json:"kind"`
	Author      string `json:"author"`
	Topic       string `json:"topic"`
	Quote       string `json:"quote"`
	Date        string `json:"date"`
	Identity    string `json:"identity"`
	Attribution string `json:"attribution"`
	Original    bool   `json:"original"`
	Conflict    bool   `json:"conflict"`
}

var byline = regexp.MustCompile(`(?i)作者|撰文|署名|文[ /：:｜丨]|执笔|\bby\b|\bauthor\b`)

// 访谈原话只归于它前方最近的说话人，不能借同段附近另一人的名字。
func speakerLabel(body string, c publicClaim) bool {
	before, _, ok := strings.Cut(body, c.Quote)
	if !ok {
		return false
	}
	i := strings.LastIndex(before, c.Attribution)
	if i < 0 {
		return false
	}
	between := before[i+len(c.Attribution):]
	label := strings.TrimSpace(c.Attribution)
	return (strings.HasSuffix(label, ":") || strings.HasSuffix(label, "：")) && utf8.RuneCountInString(between) < 160 &&
		!strings.ContainsAny(between, "：:")
}

func verifyPublicClaim(claim publicClaim, doc publicDocument, identities []publicIdentity, now time.Time) (models.ExpertPublicSource, bool) {
	var zero models.ExpertPublicSource
	if unsafeContext.MatchString(around(doc.body, claim.Quote, 320)) || !claim.Original || len(strings.Fields(claim.Quote)) > 25 || !feed.IsPublicArticleURL(claim.URL) || claim.URL != doc.URL ||
		unsafeText.MatchString(claim.Topic) || utf8.RuneCountInString(claim.Topic) > 28 || strings.TrimSpace(claim.Topic) == "" ||
		utf8.RuneCountInString(claim.Quote) < 8 || utf8.RuneCountInString(claim.Quote) > 160 || utf8.RuneCountInString(claim.Author) > 60 {
		return zero, false
	}
	for _, fragment := range []string{claim.Title, claim.Author, claim.Identity, claim.Attribution, claim.Quote} {
		if strings.TrimSpace(fragment) == "" || unsafeText.MatchString(fragment) || utf8.RuneCountInString(fragment) > 160 ||
			!strings.Contains(doc.Text, fragment) || !strings.Contains(doc.body, fragment) {
			return zero, false
		}
	}
	date, err := time.Parse("2006-01-02", claim.Date)
	if err != nil || date.After(now) || date.Year() < 1900 {
		return zero, false
	}
	foundDate := false
	for _, layout := range []string{"2006-01-02", "2006/01/02", "2006年1月2日", "2006年01月02日", "January 2, 2006", "Jan 2, 2006", "Jan. 2, 2006", "2 January 2006", "2 Jan 2006", "2006.01.02"} {
		if strings.Contains(doc.Text, date.Format(layout)) && strings.Contains(doc.body, date.Format(layout)) {
			foundDate = true
			break
		}
	}
	if !foundDate {
		return zero, false
	}
	for _, id := range identities {
		if !strings.Contains(claim.Identity, id.Name) || !strings.Contains(claim.Identity, id.Key) ||
			!strings.Contains(claim.Attribution, claim.Author) {
			continue
		}
		switch claim.Kind {
		case "authored", "interview":
			if claim.Author != id.Name {
				continue
			}
			if claim.Kind == "authored" && !byline.MatchString(claim.Attribution) {
				continue
			}
			if claim.Kind == "interview" && !speakerLabel(doc.body, claim) {
				continue
			}
		case "institution":
			if !strings.Contains(around(doc.body, claim.Quote, 120), id.Name) {
				continue
			}
		case "media":
		default:
			continue
		}
		status := "active"
		if claim.Conflict || claim.Kind == "media" {
			status = "review"
		}
		return models.ExpertPublicSource{
			URL: claim.URL, Title: claim.Title, Kind: claim.Kind, Author: claim.Author, Topic: claim.Topic, Quote: claim.Quote,
			PublishedAt: claim.Date, IdentityEvidence: claim.Identity, Anchor: id.fingerprint(), Digest: doc.digest, Status: status, CheckedAt: now,
		}, true
	}
	return zero, false
}
