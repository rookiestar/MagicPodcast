package originallink

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"

	xhtml "golang.org/x/net/html"
)

const timFeed = "https://rss.art19.com/tim-ferriss-show"
const timArchiveURL = "https://tim.blog/wp-json/wp/v2/posts?search=Tim%%20Ferriss%%20Show&per_page=100&_fields=link,date,title&page=%d"

var timEpisode = regexp.MustCompile("^#([0-9]+): (.+)$")
var timPage = regexp.MustCompile("^https://tim[.]blog/[0-9]{4}/[0-9]{2}/[0-9]{2}/[a-z0-9-]+/$")

// ArchiveProgress belongs to a single offline preview. Cache only the
// numbered post titles and their published addresses, never article bodies.
type ArchiveProgress struct {
	Pages    int
	Complete bool
	Posts    map[string]string
}

func (d *Directory) timArchive(ctx context.Context, targets []Target) Candidates {
	out := Candidates{ByID: map[uint]Decision{}}
	wanted := map[uint]string{}
	for _, t := range targets {
		parts := timEpisode.FindStringSubmatch(normalizedTitle(t.Title))
		if parts != nil && strings.Contains(t.Input.Content, "https://tim.blog/") {
			wanted[t.ID] = parts[2] + " (#" + parts[1] + ")"
		}
	}
	if len(wanted) == 0 {
		return out
	}
	archive := d.Archive
	if archive == nil {
		archive = &ArchiveProgress{}
	}
	if archive.Posts == nil {
		archive.Posts = map[string]string{}
	}
	for !archive.Complete {
		page := archive.Pages + 1
		if page > 50 {
			return Candidates{Err: fmt.Errorf("官方归档超出分页上限")}
		}
		data, err := d.read(ctx, fmt.Sprintf(timArchiveURL, page), 2<<20)
		if err != nil {
			return Candidates{Err: err}
		}
		var posts []struct {
			Link  string
			Title struct{ Rendered string }
		}
		if err := json.Unmarshal(data, &posts); err != nil {
			return Candidates{Err: err}
		}
		if posts == nil {
			return Candidates{Err: fmt.Errorf("官方归档响应缺少文章列表")}
		}
		for _, p := range posts {
			if timPage.MatchString(p.Link) && !strings.Contains(p.Link, "transcript") {
				archive.Posts[p.Link] = normalizedTitle(html.UnescapeString(p.Title.Rendered))
			}
		}
		archive.Pages = page
		archive.Complete = len(posts) < 100
		if d.SaveArchive != nil {
			if err := d.SaveArchive(); err != nil {
				return Candidates{Err: err}
			}
		} else if d.Archive == nil {
			// Daily updates only need the latest public page.
			break
		}
	}
	for _, t := range targets {
		if expected := wanted[t.ID]; expected != "" {
			out.ByID[t.ID] = archive.match(t.Input.Content, expected)
		}
	}
	return out
}

// A post number alone, a transcript or a link to another guest is insufficient.
// Require an actual anchor in the episode notes and the complete numbered title.
func (a ArchiveProgress) match(content, expected string) Decision {
	z := xhtml.NewTokenizer(strings.NewReader(content))
	hit := ""
	for {
		kind := z.Next()
		if kind == xhtml.ErrorToken {
			break
		}
		if kind != xhtml.StartTagToken {
			continue
		}
		tag, attrs := z.TagName()
		if string(tag) != "a" {
			continue
		}
		for attrs {
			key, value, more := z.TagAttr()
			attrs = more
			link := string(value)
			if string(key) != "href" || !timPage.MatchString(link) || a.Posts[link] != expected {
				continue
			}
			if hit != "" && hit != link {
				return conflict("正文包含多个相符的官方单集页")
			}
			hit = link
		}
	}
	if hit == "" {
		return Decision{Source: SourceNone, Reason: "正文与官方归档无唯一对应"}
	}
	return Decision{Source: SourceOfficial, URL: hit, Reason: "单集正文与 Tim Ferriss 官方归档地址、期号和完整标题一致"}
}
