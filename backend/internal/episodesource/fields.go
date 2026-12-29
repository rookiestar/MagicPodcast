// Package episodesource classifies changes to publisher-owned episode fields.
package episodesource

import (
	"golang.org/x/net/html"
	"golang.org/x/text/unicode/norm"
	"magicpodcast/internal/models"
	"strings"
	"time"
)

// HTML entities are decoded once by the tokenizer. Only block boundaries
// introduce whitespace: a style span splitting a word must not change it.
// Empty regards an image-only or markup-only placeholder as missing.
func Empty(value string) bool {
	return strings.TrimSpace(value) == "" || readableText(value) == ""
}

func readableText(value string) string {
	z := html.NewTokenizer(strings.NewReader(value))
	var b strings.Builder
	hidden := ""
	for {
		kind := z.Next()
		switch kind {
		case html.ErrorToken:
			return norm.NFC.String(strings.Join(strings.Fields(b.String()), " "))
		case html.TextToken:
			if hidden == "" {
				b.Write(z.Text())
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if hidden != "" {
				if kind == html.EndTagToken && tag == hidden {
					hidden = ""
				}
				continue
			}
			switch tag {
			case "script", "style", "template":
				if kind == html.StartTagToken {
					hidden = tag
				}
			case "p", "div", "br", "li", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6", "tr", "td", "th", "blockquote", "hr", "pre", "ul", "ol":
				b.WriteByte(' ')
			}
		}
	}
}

func Values(ep *models.Episode) map[string]any {
	return map[string]any{
		"title": ep.Title, "show_notes": ep.ShowNotes, "content": ep.Content,
		"episode_no": ep.EpisodeNo, "medium_url": ep.MediumURL, "published_date": ep.PublishedDate,
		"duration": ep.Duration, "link": ep.Link, "image_url": ep.ImageURL, "enclosure_type": ep.EnclosureType,
		"enclosure_length": ep.EnclosureLength, "updated_date": ep.UpdatedDate, "guid": ep.GUID,
	}
}

func Diff(old, next *models.Episode) (fields, triggers []string) {
	text := func(name, a, b string) {
		if a == b {
			return
		}
		fields = append(fields, name)
		if readableText(a) != readableText(b) {
			triggers = append(triggers, name)
		}
	}
	text("title", old.Title, next.Title)
	text("show_notes", old.ShowNotes, next.ShowNotes)
	text("content", old.Content, next.Content)
	add := func(name string, changed bool) {
		if changed {
			fields = append(fields, name)
		}
	}
	add("episode_no", old.EpisodeNo != next.EpisodeNo)
	add("medium_url", old.MediumURL != next.MediumURL)
	add("published_date", !sameTime(old.PublishedDate, next.PublishedDate))
	add("duration", old.Duration != next.Duration)
	add("link", old.Link != next.Link)
	add("image_url", old.ImageURL != next.ImageURL)
	add("enclosure_type", old.EnclosureType != next.EnclosureType)
	add("enclosure_length", old.EnclosureLength != next.EnclosureLength)
	add("updated_date", !sameOptionalTime(old.UpdatedDate, next.UpdatedDate))
	add("guid", old.GUID != next.GUID)
	return
}

func sameTime(left, right time.Time) bool {
	if left.IsZero() && right.IsZero() {
		return true
	}
	return left.Equal(right)
}

func sameOptionalTime(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return sameTime(*left, *right)
}
